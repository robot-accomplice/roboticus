package llm

import (
	"testing"

	"roboticus/internal/core"
)

// clientForConfig builds an EmbeddingClient the way the daemon does from the
// selected provider, so tests can assert the reported tier never diverges from
// the live client the daemon would actually construct.
func clientForConfig(cfg *core.Config) *EmbeddingClient {
	return newEmbeddingClientForProvider(cfg, SelectEmbeddingProvider(cfg))
}

// The reported tier must equal what the daemon-constructed client reports.
// If these ever diverge, /status and the dashboard would lie about whether
// semantic guards are live — the failure mode this whole surface exists to
// prevent.
func TestResolveEmbeddingTier_MatchesConstructedClient(t *testing.T) {
	cases := map[string]*core.Config{
		"nil config":   nil,
		"no providers": {},
		"provider with path is semantic": {
			Providers: map[string]core.ProviderConfig{
				"ollama": {URL: "http://localhost:11434", EmbeddingPath: "/api/embeddings", EmbeddingModel: "nomic-embed-text"},
			},
		},
		"provider with model but no path falls back": {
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

// The local embedder must win over a cloud one when neither is explicitly
// selected. This is the core defect fix: the bundled config carries cloud
// (google) and local (ollama) embedders, and the alphabetical scan used to
// pick google — shipping memory text to a cloud API (or failing without a key)
// when an offline, key-free embedder was already present.
func TestSelectEmbeddingProvider_LocalFirst(t *testing.T) {
	cfg := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"google": {EmbeddingPath: "/v1beta/x", EmbeddingModel: "text-embedding-004"},
			"ollama": {IsLocal: true, EmbeddingPath: "/api/embed", EmbeddingModel: "nomic-embed-text"},
			"openai": {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "text-embedding-3-small"},
		},
	}
	if got := SelectEmbeddingProvider(cfg); got != "ollama" {
		t.Fatalf("local-first selection failed: got %q, want ollama", got)
	}

	// With no local embedder, fall back to the cloud provider (sorted first).
	cloudOnly := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"google": {EmbeddingPath: "/v1beta/x", EmbeddingModel: "text-embedding-004"},
			"openai": {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "text-embedding-3-small"},
		},
	}
	if got := SelectEmbeddingProvider(cloudOnly); got != "google" {
		t.Fatalf("cloud fallback selection failed: got %q, want google", got)
	}
}

// Auto-detection must be deterministic: when several providers qualify, the
// first by sorted name is chosen on every call, regardless of map iteration
// order. Non-determinism here was a real bug (commit 2cefebf7).
func TestSelectEmbeddingProvider_DeterministicAutoDetect(t *testing.T) {
	cfg := &core.Config{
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

	fallback := ResolveEmbeddingTier(&core.Config{})
	if fallback.Mode != EmbedModeFallback || fallback.Provider != "" || fallback.Model != "" {
		t.Fatalf("fallback tier leaked provider/model: %+v", fallback)
	}
}
