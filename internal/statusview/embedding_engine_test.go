package statusview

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

	// Explicit REAL provider choice -> provider path, preserved.
	explicit := &core.Config{Providers: map[string]core.ProviderConfig{
		"ollama-local": {EmbeddingPath: "/api/embed", EmbeddingModel: "nomic-embed-text"},
	}}
	explicit.Memory.EmbeddingProvider = "ollama-local"
	got = ReadAgentStatus(nil, explicit, time.Now(), llm.EmbeddingTier{})
	if got["embedding_engine"] != string(llm.EngineProvider) {
		t.Fatalf("explicit REAL provider embedding_engine = %v, want %q", got["embedding_engine"], llm.EngineProvider)
	}

	// F4 (2026-06-26): an explicit provider that names no usable embedder (a stale/
	// legacy name like 'llama-cpp') maps to the bundled engine so the packaged sidecar
	// starts instead of stranding on the n-gram floor.
	stale := &core.Config{}
	stale.Memory.EmbeddingProvider = "llama-cpp"
	got = ReadAgentStatus(nil, stale, time.Now(), llm.EmbeddingTier{})
	if got["embedding_engine"] != string(llm.EngineBundled) {
		t.Fatalf("unresolved provider embedding_engine = %v, want %q", got["embedding_engine"], llm.EngineBundled)
	}
}
