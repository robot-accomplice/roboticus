package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"roboticus/internal/core"
)

const (
	// pullDialTimeout bounds TCP connection setup to the pull endpoint.
	pullDialTimeout = 10 * time.Second
	// pullResponseHeaderTimeout bounds the wait for the response headers so a
	// dead/hung endpoint can't block forever. It deliberately does NOT bound the
	// streaming body — a model pull legitimately streams for minutes and is
	// cancelled via ctx, not a deadline.
	pullResponseHeaderTimeout = 30 * time.Second
)

// BundledRuntimeName is the provider name of the bundled inference runtime -- the llama.cpp server
// roboticus ships and manages itself. The bundled chat and embedder models are presented exactly
// like any other provider's models: the provider name plus the REAL model file, with no
// bundled-only alias, shortcut, or label. So `roboticus models list` and the exercise/provision
// surfaces read "bundled-llama.cpp / <model-file>" the same way an Ollama model reads
// "ollama / <model>" -- the loaded model stays unambiguous and coherent if the user switches runners.
//
// It is an ALIAS of core.BundledRuntimeName, which holds the single declaration of the string.
// core cannot import llm, so the name lives in the lower package and every other reference derives
// from it; an alias cannot drift, which is why the drift test that used to hold the old copy equal
// is gone rather than retained.
const BundledRuntimeName = core.BundledRuntimeName

// pullHTTPClient streams /api/pull with connection- and header-level timeouts
// but no overall request timeout (see pullResponseHeaderTimeout).
var pullHTTPClient = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: pullDialTimeout}).DialContext,
		ResponseHeaderTimeout: pullResponseHeaderTimeout,
	},
}

// EnsureEmbeddingModel resolves the configured local embedding provider and makes
// sure its model is pulled, pulling it via Ollama's /api/pull when missing. The
// optional onStatus callback receives human-readable progress lines (used by the
// CLI to print and by the API route to log/stream). It errors when the resolved
// provider is not a local Ollama-style endpoint or has no embedding model — cloud
// embedders need no pull. It is the shared implementation behind both
// `roboticus models provision-embedder` and POST /api/models/provision-embedder.
func EnsureEmbeddingModel(ctx context.Context, cfg *core.Config, onStatus func(string)) (provider, model string, err error) {
	name := SelectEmbeddingProvider(cfg)
	if name == "" {
		return "", "", errors.New("no embedding provider configured")
	}
	// The bundled embedder is daemon-managed: a local GGUF served by the bundled llama.cpp host,
	// with NO [providers.*] config block (BundledEmbedderProviderName is reserved). Provision its
	// GGUF directly rather than looking it up in config -- the config lookup is exactly what
	// produced the prod 2026-06-26 "embedding provider \"bundled-embedder\" is not defined in
	// config" failure. ProvisionGGUF is the same fetch+verify the daemon's embedder sidecar uses,
	// and is idempotent (a no-op when the GGUF is already present and verified).
	if name == BundledEmbedderProviderName {
		spec := BundledNomicGGUF
		dest := BundledGGUFPath(cfg, spec)
		if valid, roErr := EnsureGGUFCacheWritable(cfg, spec); roErr != nil {
			return BundledRuntimeName, spec.File, fmt.Errorf("provision %s %s: %w", BundledRuntimeName, spec.File, roErr)
		} else if !valid {
			if err := ProvisionGGUF(ctx, spec, dest, pullHTTPClient, func(msg string) { emitStatus(onStatus, msg) }, nil); err != nil {
				return BundledRuntimeName, spec.File, fmt.Errorf("provision %s %s: %w", BundledRuntimeName, spec.File, err)
			}
		}
		emitStatus(onStatus, "ready")
		return BundledRuntimeName, spec.File, nil
	}
	pc, ok := cfg.Providers[name]
	if !ok {
		return "", "", fmt.Errorf("embedding provider %q is not defined in config", name)
	}
	if !pc.IsLocal {
		return name, pc.EmbeddingModel, fmt.Errorf("embedding provider %q is not local; provisioning only applies to a local embedder", name)
	}
	model = strings.TrimSpace(pc.EmbeddingModel)
	if model == "" {
		return name, "", fmt.Errorf("embedding provider %q has no embedding_model configured", name)
	}
	baseURL := strings.TrimRight(pc.URL, "/")
	if ollamaHasModel(ctx, baseURL, model) {
		emitStatus(onStatus, "already provisioned")
		return name, model, nil
	}
	emitStatus(onStatus, "pulling "+model+" (this may take a few minutes)")
	if err := ollamaPullModel(ctx, baseURL, model, onStatus); err != nil {
		return name, model, fmt.Errorf("pull %s: %w", model, err)
	}
	if !ollamaHasModel(ctx, baseURL, model) {
		return name, model, fmt.Errorf("pull reported complete but %s is still not listed by %s/api/tags", model, baseURL)
	}
	return name, model, nil
}

func emitStatus(onStatus func(string), msg string) {
	if onStatus != nil {
		onStatus(msg)
	}
}

// embedModelMatches treats "nomic-embed-text" and "nomic-embed-text:latest" as
// the same model, since Ollama appends a ":<tag>" the config usually omits.
func embedModelMatches(tag, want string) bool {
	tag = strings.TrimSpace(tag)
	return tag == want || strings.HasPrefix(tag, want+":")
}

func ollamaHasModel(ctx context.Context, baseURL, model string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/tags", nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Timeout: embedTimeout}).Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var data struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&data) != nil {
		return false
	}
	for _, m := range data.Models {
		if embedModelMatches(m.Name, model) || embedModelMatches(m.Model, model) {
			return true
		}
	}
	return false
}

// ollamaPullModel streams POST /api/pull and reports status transitions. The
// client bounds connection setup and the wait for response headers (so a dead
// endpoint can't hang forever) but NOT the streaming body — a pull can take
// minutes, and that long stream is cancelled via ctx instead.
func ollamaPullModel(ctx context.Context, baseURL, model string, onStatus func(string)) error {
	body, _ := json.Marshal(map[string]any{"name": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/pull", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := pullHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama pull returned status %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	last := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Error != "" {
			return fmt.Errorf("%s", ev.Error)
		}
		if ev.Status != "" && ev.Status != last {
			last = ev.Status
			emitStatus(onStatus, ev.Status)
		}
	}
	return scanner.Err()
}
