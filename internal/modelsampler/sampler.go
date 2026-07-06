// Package modelsampler performs live runtime-state probing of model providers
// (currently Ollama), producing modelstate.Snapshot values that capture
// model/provider execution preconditions. It is kept separate from the pure
// modelstate value type so that persistence-layer packages can serialize and
// deserialize snapshots without taking on a net/http dependency.
package modelsampler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/modelstate"
)

var (
	samplerMu sync.RWMutex
	samplerFn = sampleLive
)

func SetSamplerForTests(fn func(context.Context, *core.Config, string) modelstate.Snapshot) func() {
	samplerMu.Lock()
	prev := samplerFn
	samplerFn = fn
	samplerMu.Unlock()
	return func() {
		samplerMu.Lock()
		samplerFn = prev
		samplerMu.Unlock()
	}
}

func Sample(ctx context.Context, cfg *core.Config, model string) modelstate.Snapshot {
	samplerMu.RLock()
	fn := samplerFn
	samplerMu.RUnlock()
	if fn == nil {
		return modelstate.Snapshot{CollectedAt: time.Now().UTC().Format(time.RFC3339), Model: model}
	}
	return fn(ctx, cfg, model)
}

func SampleMany(ctx context.Context, cfg *core.Config, models []string) []modelstate.Snapshot {
	if len(models) == 0 {
		return nil
	}
	out := make([]modelstate.Snapshot, 0, len(models))
	for _, model := range models {
		if strings.TrimSpace(model) == "" {
			continue
		}
		out = append(out, Sample(ctx, cfg, model))
	}
	return out
}

func sampleLive(ctx context.Context, cfg *core.Config, model string) modelstate.Snapshot {
	s := modelstate.Snapshot{
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
		Model:       model,
	}
	provider, bareModel := splitModelSpec(model)
	s.Provider = provider
	if cfg == nil || provider == "" {
		s.StateClass = "provider_unconfigured"
		s.Errors = append(s.Errors, "provider config unavailable")
		return s
	}
	// The bundled llama.cpp chat host is a synthetic, key-free provider that
	// ProvidersFromConfig injects at route-build time (SidecarChatProvider) — it is
	// NOT a cfg.Providers entry, so the raw-map lookup below would mislabel a
	// correctly-running bundled primary as "provider_unconfigured". Recognize the
	// route and probe the sidecar for the truthful state instead.
	if llm.IsBundledChatRoute(model) {
		return sampleBundledChat(ctx, cfg, s)
	}
	prov, ok := cfg.Providers[provider]
	if !ok || strings.TrimSpace(prov.URL) == "" {
		s.StateClass = "provider_unconfigured"
		s.Errors = append(s.Errors, "provider not configured")
		return s
	}
	s.ProviderConfigured = true
	s.IsLocal = prov.IsLocal
	if strings.EqualFold(prov.Format, "ollama") || provider == "ollama" {
		return sampleOllama(ctx, strings.TrimRight(prov.URL, "/"), bareModel, s)
	}
	if !prov.IsLocal {
		s.StateClass = "provider_managed"
		return s
	}
	s.StateClass = "unsupported_local_provider"
	s.Errors = append(s.Errors, "local provider runtime-state probe not implemented for format "+prov.Format)
	return s
}

func sampleOllama(ctx context.Context, baseURL, model string, snapshot modelstate.Snapshot) modelstate.Snapshot {
	sampleCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < 500*time.Millisecond {
			cancel()
			sampleCtx, cancel = context.WithTimeout(context.Background(), remaining)
			defer cancel()
		}
	}

	client := &http.Client{Timeout: 450 * time.Millisecond}
	tagsResp, err := probeJSON(sampleCtx, client, baseURL+"/api/tags")
	if err != nil {
		snapshot.StateClass = "provider_unreachable"
		snapshot.Errors = append(snapshot.Errors, "ollama tags probe failed: "+err.Error())
		return snapshot
	}
	snapshot.ProviderReachable = true
	snapshot.ProviderHTTPStatus = tagsResp.status

	var tags ollamaTagsResponse
	if err := json.Unmarshal(tagsResp.body, &tags); err != nil {
		snapshot.StateClass = "provider_unreachable"
		snapshot.Errors = append(snapshot.Errors, "ollama tags decode failed: "+err.Error())
		return snapshot
	}
	for _, entry := range tags.Models {
		if sameModel(entry.Name, model) {
			snapshot.ModelAvailable = true
			snapshot.OllamaSizeBytes = entry.Size
			break
		}
	}
	if !snapshot.ModelAvailable {
		snapshot.StateClass = "model_missing"
		return snapshot
	}

	psResp, err := probeJSON(sampleCtx, client, baseURL+"/api/ps")
	if err != nil {
		snapshot.StateClass = "installed_unknown_runtime"
		snapshot.Errors = append(snapshot.Errors, "ollama ps probe failed: "+err.Error())
		return snapshot
	}
	if psResp.status != 0 {
		snapshot.ProviderHTTPStatus = psResp.status
	}
	var ps ollamaPSResponse
	if err := json.Unmarshal(psResp.body, &ps); err != nil {
		snapshot.StateClass = "installed_unknown_runtime"
		snapshot.Errors = append(snapshot.Errors, "ollama ps decode failed: "+err.Error())
		return snapshot
	}
	for _, entry := range ps.Models {
		if sameModel(entry.Name, model) {
			snapshot.ModelLoaded = true
			snapshot.OllamaVRAMBytes = entry.SizeVRAM
			break
		}
	}
	if snapshot.ModelLoaded {
		snapshot.StateClass = "ready"
	} else {
		snapshot.StateClass = "installed_not_loaded"
	}
	return snapshot
}

// sampleBundledChat probes the bundled llama.cpp chat sidecar's health endpoint
// on its resolved loopback port. The bundled host is a configured local runtime
// (managed by the daemon), so a running sidecar reports "ready" (no scary state
// annotation), a disabled host reports "installed_not_loaded", and an
// enabled-but-down sidecar reports the truthful "provider_unreachable" — never
// the misleading "provider_unconfigured".
func sampleBundledChat(ctx context.Context, cfg *core.Config, snapshot modelstate.Snapshot) modelstate.Snapshot {
	snapshot.IsLocal = true
	snapshot.ProviderConfigured = true
	if _, enabled := llm.EffectiveChatHost(cfg); !enabled {
		snapshot.StateClass = "installed_not_loaded"
		snapshot.Errors = append(snapshot.Errors, "bundled chat host not enabled")
		return snapshot
	}

	sampleCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < 500*time.Millisecond {
			cancel()
			sampleCtx, cancel = context.WithTimeout(context.Background(), remaining)
			defer cancel()
		}
	}

	port := llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)
	client := &http.Client{Timeout: 450 * time.Millisecond}
	resp, err := probeJSON(sampleCtx, client, llm.SidecarHealthURL(port))
	if err != nil {
		snapshot.StateClass = "provider_unreachable"
		snapshot.Errors = append(snapshot.Errors, "bundled chat sidecar health probe failed: "+err.Error())
		return snapshot
	}
	snapshot.ProviderReachable = true
	snapshot.ProviderHTTPStatus = resp.status
	snapshot.StateClass = "ready"
	return snapshot
}

type probeResult struct {
	status int
	body   []byte
}

func probeJSON(ctx context.Context, client *http.Client, url string) (probeResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return probeResult{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return probeResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	buf, err := io.ReadAll(resp.Body)
	if err != nil {
		return probeResult{}, err
	}
	if resp.StatusCode >= 400 {
		return probeResult{status: resp.StatusCode, body: buf}, fmt.Errorf("http %d", resp.StatusCode)
	}
	return probeResult{status: resp.StatusCode, body: buf}, nil
}

func splitModelSpec(spec string) (provider, model string) {
	if i := strings.Index(spec, "/"); i >= 0 {
		return spec[:i], spec[i+1:]
	}
	return spec, ""
}

func sameModel(a, b string) bool {
	a = canonicalModelName(a)
	b = canonicalModelName(b)
	return a == b
}

func canonicalModelName(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	for _, prefix := range []string{"ollama/", "openrouter/", "openai/", "anthropic/", "google/", "moonshot/", "deepseek/"} {
		if strings.HasPrefix(s, prefix) {
			return strings.TrimPrefix(s, prefix)
		}
	}
	return s
}

type ollamaTagsResponse struct {
	Models []struct {
		Name string `json:"name"`
		Size uint64 `json:"size"`
	} `json:"models"`
}

type ollamaPSResponse struct {
	Models []struct {
		Name     string `json:"name"`
		SizeVRAM uint64 `json:"size_vram"`
	} `json:"models"`
}
