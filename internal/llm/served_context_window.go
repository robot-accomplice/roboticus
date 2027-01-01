// Code organization: part of package llm. The window a LOCAL server reports for itself.

package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	// servedWindowProbeTimeout bounds one /v1/models probe. The server is on this machine, so a
	// healthy one answers in milliseconds; the bound only caps the cost of a dead one.
	servedWindowProbeTimeout = 2 * time.Second
	// servedWindowRefresh is how long a probe result stands. A local server can be restarted with
	// another model or --max-context, so the answer is re-read rather than kept for the process life.
	servedWindowRefresh = 5 * time.Minute
	// servedModelsPath is the OpenAI-compatible model listing, relative to the provider URL.
	servedModelsPath = "/v1/models"
	// servedPropsPath is llama-server's runtime properties endpoint, which exposes
	// default_generation_settings.n_ctx when /v1/models omits the serving context window (#439).
	servedPropsPath = "/props"
	// singleModelServerKey stores the serving window for a single-model server (llama-server
	// /props) so configured model aliases still resolve to the live serving n_ctx.
	singleModelServerKey = "*"
)

// servedWindowCache holds the last probe of each local provider: model id -> window.
type servedWindowCache struct {
	mu      sync.Mutex
	entries map[string]servedWindowEntry
}

type servedWindowEntry struct {
	windows map[string]int
	at      time.Time
}

// servedContextWindow returns the context window a LOCAL provider's server reports for the
// route's model, or 0 when the provider is remote, the server does not answer, or it reports no
// serving window for that model.
//
// Before this, a local OpenAI-compatible server that is not the bundled chat host (Strata) was
// budgeted from the model NAME: qwen3.* -> 262144, while Strata served 32768 (2026-12-05).
func (s *Service) servedContextWindow(routeSpec string) int {
	if s == nil {
		return 0
	}
	provider, model := splitModelSpec(strings.TrimSpace(routeSpec))
	client, ok := s.providers[provider]
	if !ok || client == nil || client.provider == nil || !client.provider.IsLocal || client.provider.URL == "" {
		return 0
	}
	s.servedWindows.mu.Lock()
	defer s.servedWindows.mu.Unlock()
	entry, ok := s.servedWindows.entries[provider]
	if !ok || time.Since(entry.at) > servedWindowRefresh {
		entry = servedWindowEntry{windows: probeServedWindows(provider, client.provider.URL), at: time.Now()}
		if s.servedWindows.entries == nil {
			s.servedWindows.entries = make(map[string]servedWindowEntry)
		}
		s.servedWindows.entries[provider] = entry
	}
	if w := entry.windows[strings.ToLower(model)]; w > 0 {
		return w
	}
	return entry.windows[singleModelServerKey]
}

// probeServedWindows reads GET {url}/v1/models and returns model id -> serving window. Only fields
// that name the window the server ACCEPTS count: context_length (Strata), max_model_len (vLLM) and
// meta.n_ctx. llama.cpp's meta.n_ctx_train is the training window, not the serving one, and is
// ignored. When /v1/models yields no serving window, probeLlamaServerProps checks GET {url}/props
// for llama-server's default_generation_settings.n_ctx (#439).
func probeServedWindows(provider, baseURL string) map[string]int {
	ctx, cancel := context.WithTimeout(context.Background(), servedWindowProbeTimeout)
	defer cancel()
	base := strings.TrimSuffix(strings.TrimSuffix(baseURL, "/"), "/v1")
	url := base + servedModelsPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Info().Err(err).Str("provider", provider).Msg("served window probe: no answer; the route uses the model-name table")
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Data []struct {
			ID            string `json:"id"`
			ContextLength int    `json:"context_length"`
			MaxModelLen   int    `json:"max_model_len"`
			Meta          struct {
				NCtx int `json:"n_ctx"`
			} `json:"meta"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&body) != nil {
		log.Info().Int("status", resp.StatusCode).Str("provider", provider).Msg("served window probe: unreadable model list; the route uses the model-name table")
		return nil
	}
	windows := make(map[string]int, len(body.Data))
	for _, m := range body.Data {
		w := m.ContextLength
		if w <= 0 {
			w = m.MaxModelLen
		}
		if w <= 0 {
			w = m.Meta.NCtx
		}
		if w > 0 {
			windows[strings.ToLower(m.ID)] = w
		}
	}
	if len(windows) == 0 {
		if nCtx, modelPath := probeLlamaServerProps(ctx, base); nCtx > 0 {
			if modelPath != "" {
				windows[strings.ToLower(modelPath)] = nCtx
			}
			windows[singleModelServerKey] = nCtx
		}
	} else if len(windows) == 1 {
		// Standalone llama-server reports meta.n_ctx in /v1/models under the full GGUF
		// file path while roboticus.toml often uses a short model alias (e.g. qwen3-30b-a3b).
		// Bind singleModelServerKey only when the sole /v1/models entry is a GGUF/file path
		// so named multi-model servers never cross-match another model's window (#439).
		for id, w := range windows {
			if strings.HasSuffix(id, ".gguf") || strings.ContainsAny(id, `/\`) {
				windows[singleModelServerKey] = w
			}
		}
	}
	// Recorded on every probe, so the window a turn was budgeted against can be traced to the
	// server's own answer, not inferred.
	log.Info().Str("provider", provider).Interface("windows", windows).Msg("served window probe: the local server reported its context window")
	return windows
}

func probeLlamaServerProps(ctx context.Context, base string) (int, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+servedPropsPath, nil)
	if err != nil {
		return 0, ""
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, ""
	}
	var props struct {
		ModelPath                 string `json:"model_path"`
		DefaultGenerationSettings struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if json.NewDecoder(resp.Body).Decode(&props) != nil {
		return 0, ""
	}
	return props.DefaultGenerationSettings.NCtx, strings.TrimSpace(props.ModelPath)
}
