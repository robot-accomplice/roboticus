package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
)

// EmbeddingTier reports the embedding strength resolved for a config. Status,
// CLI, UI, and benchmark surfaces use it so the active behavioral-correction
// tier is visible instead of silently degrading. BuildEmbedder constructs the
// live client and this tier together, so the two cannot drift.
type EmbeddingTier struct {
	Mode     string `json:"mode"`             // EmbedModeProvider | EmbedModeFallback
	Provider string `json:"provider"`         // selected provider name, "" on fallback
	Model    string `json:"model"`            // embedding model, "" on fallback
	URL      string `json:"url,omitempty"`    // resolved provider base URL (for runtime probe)
	IsLocal  bool   `json:"is_local"`         // true for a local (ollama) provider; gates the runtime probe/pin
	Detail   string `json:"detail,omitempty"` // why a configured embedder fell back (e.g. unreachable)
}

// SelectEmbeddingProvider returns the provider name used for embeddings:
// memory.embedding_provider when set, else a local provider with embedding
// config (preferred so the offline, key-free embedder wins over a cloud one),
// else any provider with embedding config. Names are scanned in sorted order
// for determinism. Returns "" when no provider qualifies (n-gram fallback).
// embeddingProviderIsConfigured reports whether name resolves to a real configured
// provider embedder: a cfg.Providers entry declaring an embedding model or endpoint.
// The reserved bundled name and stale/unresolved names (e.g. legacy 'llama-cpp') are
// NOT configured provider embedders — they route to the bundled embedder, so both the
// provider selection and the engine resolution treat "names a real provider embedder"
// identically and an install that names a non-existent embedder activates the packaged
// sidecar instead of stranding on the n-gram floor.
func embeddingProviderIsConfigured(cfg *core.Config, name string) bool {
	if cfg == nil || name == "" || name == BundledEmbedderProviderName {
		return false
	}
	pc, ok := cfg.Providers[name]
	return ok && (pc.EmbeddingModel != "" || pc.EmbeddingPath != "")
}

func SelectEmbeddingProvider(cfg *core.Config) string {
	if cfg == nil {
		return ""
	}
	if name := strings.TrimSpace(cfg.Memory.EmbeddingProvider); name != "" {
		if embeddingProviderIsConfigured(cfg, name) {
			return name
		}
		// The configured embedding_provider names no usable embedder — the reserved
		// bundled name itself, a stale/legacy name (e.g. 'llama-cpp' from before the
		// bundled-embedder rename, the prod 2026-06-26 case), or a typo. Route to the
		// packaged bundled embedder rather than stranding the correction layer on the
		// n-gram floor: kopos ships exactly one local llama.cpp embedder, the
		// bundled sidecar; it provisions on demand and degrades to n-gram only if it
		// genuinely cannot run. No-gated-empty-seam: the packaged embedder must not
		// require the exact reserved name to activate.
		return BundledEmbedderProviderName
	}
	// No explicit embedding_provider. The bundled runtime (bundled-llama.cpp) is the
	// default whenever the resolved engine is bundled -- which includes the standing
	// default (nothing configured). A turnkey provider (ollama, sglang, ...) is a
	// SUPPORTED option, never a default: it is auto-selected ONLY when the engine
	// explicitly resolves to a provider. Selecting a turnkey provider merely because
	// MergeBundledProviders injected it is the defect that made an engine=bundled config
	// -- naming no ollama -- probe http://localhost:11434 on boot and on every sidecar
	// unavailability rebind. See rule bundled-llama-cpp-is-the-only-bundled-runtime-name.
	if EffectiveEmbeddingEngine(cfg) == EngineBundled {
		return BundledEmbedderProviderName
	}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	// Prefer a local embedding provider over a cloud one: local is offline and
	// needs no API key, and shipping memory text to a cloud embedder when a
	// local option exists is a privacy/cost regression.
	for _, name := range names {
		pc := cfg.Providers[name]
		if pc.IsLocal && (pc.EmbeddingModel != "" || pc.EmbeddingPath != "") {
			return name
		}
	}
	for _, name := range names {
		pc := cfg.Providers[name]
		if pc.EmbeddingModel != "" || pc.EmbeddingPath != "" {
			return name
		}
	}
	return ""
}

// ResolveEmbeddingTier reports the configured embedding tier for cfg without
// probing reachability. "semantic" only when the selected provider declares an
// embedding endpoint path (what Embed requires to call out); otherwise the
// n-gram fallback. BuildEmbedder layers a reachability probe on top of this.
func ResolveEmbeddingTier(cfg *core.Config) EmbeddingTier {
	name := SelectEmbeddingProvider(cfg)
	if name == "" {
		return EmbeddingTier{Mode: EmbedModeFallback}
	}
	if name == BundledEmbedderProviderName {
		// The bundled sidecar is not a cfg.Providers entry; report the configured
		// intent. BuildEmbedder layers the reachability+validation probe.
		return EmbeddingTier{Mode: EmbedModeProvider, Provider: name, Model: sidecarModelName}
	}
	pc, ok := cfg.Providers[name]
	if !ok || pc.EmbeddingPath == "" {
		return EmbeddingTier{Mode: EmbedModeFallback}
	}
	return EmbeddingTier{
		Mode:     EmbedModeProvider,
		Provider: name,
		Model:    pc.EmbeddingModel,
	}
}

// providerFromConfig builds an llm.Provider from the named config provider, or
// nil when the name is empty or the provider is unknown (caller treats nil as
// the n-gram floor).
func providerFromConfig(cfg *core.Config, name string) *Provider {
	if cfg == nil || name == "" {
		return nil
	}
	pc, ok := cfg.Providers[name]
	if !ok {
		return nil
	}
	return &Provider{
		Name:           name,
		URL:            pc.URL,
		Format:         APIFormat(pc.Format),
		EmbeddingPath:  pc.EmbeddingPath,
		EmbeddingModel: pc.EmbeddingModel,
		IsLocal:        pc.IsLocal,
	}
}

// newEmbeddingClientForProvider builds a client from the named provider's
// config, mirroring the daemon's construction. Returns the n-gram client when
// the name is empty or the provider is unknown.
func newEmbeddingClientForProvider(cfg *core.Config, name string) *EmbeddingClient {
	return NewEmbeddingClient(providerFromConfig(cfg, name))
}

// IsLocal reports whether the client targets a local (offline) provider.
func (ec *EmbeddingClient) IsLocal() bool {
	if ec == nil {
		return false
	}
	p := ec.provider.Load()
	return p != nil && p.IsLocal
}

// Probe verifies the configured provider can actually produce an embedding,
// returning the underlying error instead of masking it with the n-gram
// fallback the way Embed does. It is the basis for honest tier reporting: a
// local embedder that is unreachable or whose model is not pulled must report
// (and run on) the fallback floor rather than claim semantic strength. Probe
// uses the OpenAI-compatible embedding shape, which is what local embedders
// (e.g. Ollama at /api/embed) speak.
func (ec *EmbeddingClient) Probe(ctx context.Context) error {
	if ec == nil {
		return errors.New("no embedding provider configured")
	}
	p := ec.provider.Load()
	if p == nil || p.EmbeddingPath == "" {
		return errors.New("no embedding provider configured")
	}
	rawBody, _ := json.Marshal(map[string]any{
		"input": []string{"probe"},
		"model": p.EmbeddingModel,
	})
	url := strings.TrimRight(p.URL, "/") + p.EmbeddingPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	ec.setAuth(req, p)

	resp, err := ec.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("embedding provider returned status %d", resp.StatusCode)
	}
	// A 200 is not enough: a response whose envelope we cannot parse (e.g. a
	// shape mismatch) yields empty vectors and a silently dead semantic tier.
	// Require a real vector so the reachability probe reflects usability.
	var parsed embeddingResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return fmt.Errorf("decoding embedding response: %w", err)
	}
	vecs := parsed.vectors()
	if len(vecs) == 0 || len(vecs[0]) == 0 {
		return errors.New("embedding provider returned no usable vectors")
	}
	return nil
}

// resolveAndProbe resolves the embedding provider for cfg (local-first) and —
// for a local provider — probes reachability within timeout. It returns the
// provider to bind together with the honest tier they jointly represent: on
// probe failure it returns (nil, fallback-with-Detail) so callers never bind or
// report a tier the embedder cannot deliver. Cloud providers are trusted as
// configured (no boot-time external call); their transient failures are handled
// by Embed's per-call fallback. A nil provider means the n-gram floor.
func resolveAndProbe(ctx context.Context, cfg *core.Config, timeout time.Duration) (*Provider, EmbeddingTier) {
	// Explicit bundled-embedder selection resolves to the daemon-managed nomic
	// sidecar: a reachable, validated bundled embedder always beats the n-gram
	// floor — in the CLI path and the daemon startup window alike, not only via
	// the daemon's OnHealthy rebind. Named + honest in logs/status.
	if SelectEmbeddingProvider(cfg) == BundledEmbedderProviderName {
		return resolveBundledSidecar(ctx, timeout)
	}
	tier := ResolveEmbeddingTier(cfg)
	if tier.Mode == EmbedModeFallback {
		return nil, tier
	}
	p := providerFromConfig(cfg, tier.Provider)
	if p == nil {
		return nil, EmbeddingTier{Mode: EmbedModeFallback}
	}
	if !p.IsLocal {
		tier.URL = p.URL
		return p, tier
	}
	tier.IsLocal = true
	probeCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		probeCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := NewEmbeddingClient(p).Probe(probeCtx); err != nil {
		log.Warn().Str("provider", tier.Provider).Str("model", tier.Model).Err(err).
			Msg("local embedder unreachable; running on n-gram fallback (run `kopos models provision-embedder`)")
		return nil, EmbeddingTier{
			Mode:   EmbedModeFallback,
			Detail: fmt.Sprintf("%s unreachable: %v", tier.Provider, err),
		}
	}
	tier.URL = p.URL
	return p, tier
}

// resolveBundledSidecar resolves the explicitly-selected bundled embedder: it
// probes the daemon-managed nomic sidecar (at the env/default port) and binds it
// only if it passes the SAME fail-closed validation the daemon uses before
// BindProvider (correct dimensionality + non-degenerate + semantically ordered),
// because Embed silently falls back to the n-gram floor on error and binding a
// broken sidecar would quietly poison the persisted vector space. On failure it
// degrades honestly to the n-gram floor with a diagnostic Detail.
func resolveBundledSidecar(ctx context.Context, timeout time.Duration) (*Provider, EmbeddingTier) {
	port := SidecarPortFromEnv(EnvEmbedderPort, DefaultSidecarPort)
	p := SidecarProvider(port)
	probeCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		probeCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := ValidateSidecarEmbeddings(probeCtx, NewEmbeddingClient(p)); err != nil {
		log.Warn().Str("provider", p.Name).Int("port", port).Err(err).
			Msg("bundled embedder selected but unavailable; running on n-gram fallback (start the daemon / run `kopos models provision-embedder`)")
		return nil, EmbeddingTier{
			Mode:   EmbedModeFallback,
			Detail: fmt.Sprintf("%s unavailable: %v", p.Name, err),
		}
	}
	log.Info().Str("provider", p.Name).Int("port", port).Msg("bundled embedder validated; bound semantic tier")
	return p, EmbeddingTier{
		Mode:     EmbedModeProvider,
		Provider: p.Name,
		Model:    p.EmbeddingModel,
		URL:      p.URL,
		IsLocal:  true,
	}
}

// BuildEmbedder resolves the embedding provider (local-first), constructs the
// client, and reports the honest post-probe tier. The returned client and tier
// cannot drift because they come from the same resolution. See resolveAndProbe
// for the resolution and probe rules.
func BuildEmbedder(ctx context.Context, cfg *core.Config, timeout time.Duration) (*EmbeddingClient, EmbeddingTier) {
	p, tier := resolveAndProbe(ctx, cfg, timeout)
	ec := NewEmbeddingClient(p)
	captureRuntimeVersion(ctx, ec, tier)
	return ec, tier
}

// captureRuntimeVersion best-effort probes the embedder runtime version (ollama)
// and records it on the client for the embedding_version fingerprint. Non-ollama
// or unreachable runtimes leave it empty (the fingerprint then omits a runtime).
func captureRuntimeVersion(ctx context.Context, ec *EmbeddingClient, tier EmbeddingTier) {
	// Only ollama exposes /api/version; probing a cloud provider's URL is a
	// guaranteed-failing spurious call, so gate on the local provider.
	if ec == nil || tier.Mode != EmbedModeProvider || !tier.IsLocal || tier.URL == "" {
		return
	}
	if v, err := ProbeOllamaVersion(ctx, tier.URL); err == nil {
		ec.setRuntimeVersion(v)
	}
}

// Rebind re-resolves the embedding provider from cfg and swaps it into this
// client in place, returning the new honest tier. Because every consumer shares
// this one *EmbeddingClient, a single Rebind activates (or honestly degrades)
// the semantic tier everywhere at once — memory ingestion/retrieval, the
// pipeline behavioral guards, and the plugin/tool routes — without a daemon
// restart and without re-pointing any holder.
func (ec *EmbeddingClient) Rebind(ctx context.Context, cfg *core.Config, timeout time.Duration) EmbeddingTier {
	p, tier := resolveAndProbe(ctx, cfg, timeout)
	ec.setProvider(p)
	captureRuntimeVersion(ctx, ec, tier)
	ec.providerChanged()
	return tier
}
