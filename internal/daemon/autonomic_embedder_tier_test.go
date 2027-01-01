package daemon

import (
	"testing"

	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// WHY (KOP-457): the autonomic report runs on every maintenance tick. Without the live tier its
// capability check probed the embedder sidecar each minute (a validation embed plus an INFO line,
// 2,701 copies on loyd). The daemon must hand the mechanic the tier it already tracks, and that
// tier must be read per call so a later rebind or degrade is seen.
func TestAutonomicMechanicDeps_SuppliesTheLiveEmbeddingTier(t *testing.T) {
	cfg := core.DefaultConfig()
	state := &api.AppState{}
	d := &Daemon{cfg: &cfg, appState: state}

	deps := d.autonomicMechanicDeps()
	if deps.LiveEmbeddingTier == nil {
		t.Fatal("LiveEmbeddingTier is nil: the capability check would probe the sidecar on every tick")
	}
	state.SetEmbeddingTier(llm.EmbeddingTier{Mode: llm.EmbedModeProvider, Provider: "bundled-embedder"})
	if got := deps.LiveEmbeddingTier(); got.Provider != "bundled-embedder" {
		t.Errorf("LiveEmbeddingTier() = %+v; it must read the tier at call time, not at build time", got)
	}
}
