package llm

import (
	"testing"

	"roboticus/internal/core"
)

func cfgWith(engine, provider string) *core.Config {
	c := &core.Config{}
	c.Memory.EmbeddingEngine = engine
	c.Memory.EmbeddingProvider = provider
	return c
}

// cfgWithConfiguredEmbedder builds a config whose embedding_provider names a REAL
// configured provider embedder (declares an embedding endpoint), so it resolves to
// the provider path rather than the bundled fallback.
func cfgWithConfiguredEmbedder(name string) *core.Config {
	c := &core.Config{Providers: map[string]core.ProviderConfig{
		name: {EmbeddingPath: "/v1/embeddings", EmbeddingModel: "x-embed"},
	}}
	c.Memory.EmbeddingProvider = name
	return c
}

func TestEffectiveEmbeddingEngine_Migration(t *testing.T) {
	cases := []struct {
		name string
		cfg  *core.Config
		want EngineKind
	}{
		// Standing default: an implicit install (nothing chosen) adopts bundled.
		{"implicit adopts bundled", cfgWith("", ""), EngineBundled},
		// Explicit engine wins.
		{"explicit bundled", cfgWith("bundled", ""), EngineBundled},
		{"explicit ollama -> provider", cfgWith("ollama", ""), EngineProvider},
		{"explicit custom -> provider", cfgWith("custom", ""), EngineProvider},
		// A preserved choice: an explicit provider (no engine) that RESOLVES to a real
		// configured embedder stays on the provider path, NOT silently switched.
		{"explicit REAL provider preserved", cfgWithConfiguredEmbedder("ollama-local"), EngineProvider},
		// F4 (2026-06-26): an explicit provider that names NO usable embedder — a stale/
		// legacy name like 'llama-cpp' (prod's case), or a typo — must NOT stay on the
		// provider path and strand on the n-gram floor. It maps to the bundled engine so
		// the packaged sidecar starts (degrade-not-regress). This deliberately changes the
		// prior "preserve explicit choice even if unresolved" decision — the F4 cause.
		{"explicit UNRESOLVED provider -> bundled", cfgWith("", "llama-cpp"), EngineBundled},
		// An explicit engine overrides even an explicit provider.
		{"engine overrides provider", cfgWith("bundled", "ollama-local"), EngineBundled},
		// nil config defaults to bundled.
		{"nil cfg -> bundled", nil, EngineBundled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffectiveEmbeddingEngine(tc.cfg); got != tc.want {
				t.Fatalf("EffectiveEmbeddingEngine = %q, want %q", got, tc.want)
			}
		})
	}
}
