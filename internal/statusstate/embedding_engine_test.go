package statusstate

import (
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// TestReadAgentStatus_ReportsEmbeddingEngine pins that status surfaces the
// active embedder backend, so operators can see whether the bundled sidecar is
// the selected engine (distinct from the live tier/mode).
func TestReadAgentStatus_ReportsEmbeddingEngine(t *testing.T) {
	// Implicit install -> bundled is the standing default.
	implicit := &core.Config{}
	got := ReadAgentStatus(nil, implicit, time.Now(), llm.EmbeddingTier{})
	if got["embedding_engine"] != string(llm.EngineBundled) {
		t.Fatalf("implicit config embedding_engine = %v, want %q", got["embedding_engine"], llm.EngineBundled)
	}

	// Explicit provider choice -> provider path, preserved.
	explicit := &core.Config{}
	explicit.Memory.EmbeddingProvider = "ollama-local"
	got = ReadAgentStatus(nil, explicit, time.Now(), llm.EmbeddingTier{})
	if got["embedding_engine"] != string(llm.EngineProvider) {
		t.Fatalf("explicit provider embedding_engine = %v, want %q", got["embedding_engine"], llm.EngineProvider)
	}
}
