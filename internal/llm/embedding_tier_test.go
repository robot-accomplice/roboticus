package llm

import (
	"testing"

	"roboticus/internal/core"
)

// clientForConfig builds an EmbeddingClient the way the daemon does from the
// selected provider, so tests can assert the reported tier never diverges from
// the live client the daemon would actually construct.
func clientForConfig(cfg *core.Config) *EmbeddingClient {
	return NewEmbeddingClient(providerFromConfig(cfg, SelectEmbeddingProvider(cfg)))
}

// The reported tier must equal what the daemon-constructed client reports.
// If these ever diverge, /status and the dashboard would lie about whether
// semantic guards are live — the failure mode this whole surface exists to
// prevent.
func TestResolveEmbeddingTier_MatchesConstructedClient(t *testing.T) {
	// Scoped to non-bundled resolution: for the bundled default, ResolveEmbeddingTier reports
	// the CONFIGURED intent (semantic) while a non-probing client construction is n-gram until
	// the sidecar validates -- a deliberate tier-vs-probe distinction, not this test's subject.
	cases := map[string]*core.Config{
		"nil config": nil,
		"provider-engine, no providers falls back": {
			Memory: core.MemoryConfig{EmbeddingEngine: string(EngineProvider)},
		},
		"explicit provider with path is semantic": {
			Memory: core.MemoryConfig{EmbeddingProvider: "ollama"},
			Providers: map[string]core.ProviderConfig{
				"ollama": {URL: "http://localhost:11434", EmbeddingPath: "/api/embeddings", EmbeddingModel: "nomic-embed-text"},
			},
		},
		"explicit provider with model but no path falls back": {
			Memory: core.MemoryConfig{EmbeddingProvider: "halfconfigured"},
			Providers: map[string]core.ProviderConfig{
				"halfconfigured": {EmbeddingModel: "nomic-embed-text"},
			},
		},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			got := ResolveEmbeddingTier(cfg)
			want := clientForConfig(cfg).Mode()
			if got.Mode != want {
				t.Fatalf("tier mode %q != constructed client mode %q", got.Mode, want)
			}
		})
	}
}

// memory.embedding_provider is an explicit operator choice and must win over
// auto-detection even when other providers also qualify.
func TestSelectEmbeddingProvider_ExplicitWins(t *testing.T) {
	cfg := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"aaa": {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "a-model"},
			"zzz": {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "z-model"},
		},
	}
	cfg.Memory.EmbeddingProvider = "zzz"
	if got := SelectEmbeddingProvider(cfg); got != "zzz" {
		t.Fatalf("explicit provider not honored: got %q, want zzz", got)
	}
}

// A configured embedding_provider that names NO usable embedder — a stale/legacy
// name like 'llama-cpp' from before the bundled-embedder rename (the prod
// 2026-06-26 case, where embedding_provider='llama-cpp' carried no embedding_path),
// or a typo — must map to the bundled embedder, NOT strand the correction layer on
// the n-gram floor. The packaged embedder must not require the exact reserved name.
func TestSelectEmbeddingProvider_UnresolvedNameMapsToBundled(t *testing.T) {
	legacy := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"llama-cpp": {}, // present but no embedding_path/model — not a usable embedder
		},
	}
	legacy.Memory.EmbeddingProvider = "llama-cpp"
	if got := SelectEmbeddingProvider(legacy); got != BundledEmbedderProviderName {
		t.Fatalf("legacy/unresolved embedding_provider must map to the bundled embedder: got %q, want %q", got, BundledEmbedderProviderName)
	}

	unknown := &core.Config{}
	unknown.Memory.EmbeddingProvider = "nonexistent-embedder"
	if got := SelectEmbeddingProvider(unknown); got != BundledEmbedderProviderName {
		t.Fatalf("unknown embedding_provider must map to the bundled embedder: got %q, want %q", got, BundledEmbedderProviderName)
	}
}

// Absent an explicit embedding_provider, bundled-llama.cpp is the default and NO turnkey
// provider is auto-selected — not a cloud one (no memory-text leak / key requirement) and
// not a local one. This SUPERSEDES the old local-first auto-select: the offline, key-free
// bundled embedder as the standing default is the stronger form of the same no-cloud-leak
// guarantee. See rule bundled-llama-cpp-is-the-only-bundled-runtime-name.
func TestSelectEmbeddingProvider_TurnkeyProvidersAreNeverAutoSelected(t *testing.T) {
	cfg := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"google": {EmbeddingPath: "/v1beta/x", EmbeddingModel: "text-embedding-004"},
			"ollama": {IsLocal: true, EmbeddingPath: "/api/embed", EmbeddingModel: "nomic-embed-text"},
			"openai": {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "text-embedding-3-small"},
		},
	}
	if got := SelectEmbeddingProvider(cfg); got != BundledEmbedderProviderName {
		t.Fatalf("no explicit provider must resolve to %q, not an auto-selected turnkey provider: got %q", BundledEmbedderProviderName, got)
	}

	// Cloud-only, still no explicit selection: bundled, never the cloud provider — the
	// no-memory-to-cloud guarantee, now via the default rather than a local-first scan.
	cloudOnly := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"google": {EmbeddingPath: "/v1beta/x", EmbeddingModel: "text-embedding-004"},
			"openai": {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "text-embedding-3-small"},
		},
	}
	if got := SelectEmbeddingProvider(cloudOnly); got != BundledEmbedderProviderName {
		t.Fatalf("cloud-only + no explicit provider must resolve to bundled, never leak to cloud: got %q", got)
	}

	// An EXPLICIT choice is honored — supported, just never a default.
	explicit := &core.Config{
		Memory:    core.MemoryConfig{EmbeddingProvider: "openai"},
		Providers: cloudOnly.Providers,
	}
	if got := SelectEmbeddingProvider(explicit); got != "openai" {
		t.Fatalf("explicit embedding_provider must be honored: got %q, want openai", got)
	}
}

// On the explicit provider-engine path (embedding_engine names a provider, not the bundled
// default), selection among the configured providers must be deterministic: first by sorted
// name on every call, regardless of map iteration order. Non-determinism here was a real bug
// (commit 2cefebf7). Note this path is only reached by explicit opt-out from bundled -- the
// default never auto-selects (see TestSelectEmbeddingProvider_TurnkeyProvidersAreNeverAutoSelected).
func TestSelectEmbeddingProvider_DeterministicOnProviderEngine(t *testing.T) {
	cfg := &core.Config{
		Memory: core.MemoryConfig{EmbeddingEngine: string(EngineProvider)}, // explicit provider engine, no named provider
		Providers: map[string]core.ProviderConfig{
			"zeta":  {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "z"},
			"alpha": {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "a"},
			"mid":   {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "m"},
		},
	}
	for i := 0; i < 50; i++ {
		if got := SelectEmbeddingProvider(cfg); got != "alpha" {
			t.Fatalf("non-deterministic selection: got %q, want alpha", got)
		}
	}
}

// A semantic tier carries the model name through for surfacing; the fallback
// tier carries no provider or model so surfaces can't imply configured strength.
func TestResolveEmbeddingTier_CarriesModelAndProvider(t *testing.T) {
	cfg := &core.Config{
		Memory: core.MemoryConfig{EmbeddingProvider: "ollama"}, // explicit selection; auto-select retired
		Providers: map[string]core.ProviderConfig{
			"ollama": {EmbeddingPath: "/api/embeddings", EmbeddingModel: "nomic-embed-text"},
		},
	}
	tier := ResolveEmbeddingTier(cfg)
	if tier.Mode != EmbedModeProvider {
		t.Fatalf("mode = %q, want %q", tier.Mode, EmbedModeProvider)
	}
	if tier.Provider != "ollama" || tier.Model != "nomic-embed-text" {
		t.Fatalf("provider/model = %q/%q, want ollama/nomic-embed-text", tier.Provider, tier.Model)
	}

	// Genuine fallback: opted out of bundled (provider engine) with no provider named. An empty
	// config is NOT fallback anymore -- it resolves to the bundled default.
	fallback := ResolveEmbeddingTier(&core.Config{Memory: core.MemoryConfig{EmbeddingEngine: string(EngineProvider)}})
	if fallback.Mode != EmbedModeFallback || fallback.Provider != "" || fallback.Model != "" {
		t.Fatalf("fallback tier leaked provider/model: %+v", fallback)
	}
}
