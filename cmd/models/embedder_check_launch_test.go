package models

import (
	"testing"

	"roboticus/internal/llm"
)

// embedder-check launches the bundled embedder itself only when that is what the operator
// configured and nothing already answers. A reachable embedder is used as it is (a running daemon's
// sidecar is never disturbed), and a host configured for another engine is not given a bundled pass.
func TestEmbedderCheckLaunchesTheBundledEmbedderOnlyWhenNeeded(t *testing.T) {
	semantic := llm.EmbeddingTier{Mode: llm.EmbedModeProvider}
	floor := llm.EmbeddingTier{Mode: llm.EmbedModeFallback}
	for name, c := range map[string]struct {
		engine llm.EngineKind
		tier   llm.EmbeddingTier
		want   bool
	}{
		"bundled, nothing answering":          {llm.EngineBundled, floor, true},
		"bundled, a daemon's sidecar answers": {llm.EngineBundled, semantic, false},
		"another engine, nothing answering":   {llm.EngineKind("ollama"), floor, false},
	} {
		if got := embedderCheckShouldLaunchBundled(c.engine, c.tier); got != c.want {
			t.Errorf("%s: launch = %v, want %v", name, got, c.want)
		}
	}
}
