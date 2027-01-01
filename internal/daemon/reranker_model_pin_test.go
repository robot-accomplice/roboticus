package daemon

import (
	"testing"

	"roboticus/internal/core"
)

// TestEffectiveLLMRerankerModel_PinsPrimaryWhenUnset (RCA CC-4): an unconfigured LLM
// reranker must bind to the local primary, not fall through to the router (which could
// pick a cloud fallback per rerank). A configured model is honoured as-is.
func TestEffectiveLLMRerankerModel_PinsPrimaryWhenUnset(t *testing.T) {
	cfg := &core.Config{}
	cfg.Models.Primary = "bundled-llama.cpp/bundled-local"

	cfg.Memory.LLMRerankerModel = ""
	if got := effectiveLLMRerankerModel(cfg); got != "bundled-llama.cpp/bundled-local" {
		t.Fatalf("unset reranker model = %q, want the local primary", got)
	}

	cfg.Memory.LLMRerankerModel = "  ollama/qwen2.5:7b  "
	if got := effectiveLLMRerankerModel(cfg); got != "ollama/qwen2.5:7b" {
		t.Fatalf("configured reranker model = %q, want the trimmed configured value", got)
	}
}
