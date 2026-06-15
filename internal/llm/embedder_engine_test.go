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
		// A preserved legacy choice: an explicit provider (no engine) stays on the
		// provider path, NOT silently switched to bundled.
		{"explicit provider preserved", cfgWith("", "ollama-local"), EngineProvider},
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
