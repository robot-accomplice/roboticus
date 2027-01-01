package statusview

import (
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// The dashboard's first-run checklist reads chat_route_configured from agent.status. The
// field must carry the router's answer, and be false when there is no LLM service at all.
func TestReadAgentStatus_ReportsChatRouteConfigured(t *testing.T) {
	got := ReadAgentStatus(nil, &core.Config{}, time.Now(), llm.EmbeddingTier{})
	if got["chat_route_configured"] != false {
		t.Fatalf("no LLM service: chat_route_configured = %v, want false", got["chat_route_configured"])
	}

	svc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "bundled-llama.cpp", IsLocal: true}},
		Primary:   "bundled-llama.cpp/bundled-local",
	}, nil)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	got = ReadAgentStatus(svc, &core.Config{}, time.Now(), llm.EmbeddingTier{})
	if got["chat_route_configured"] != true {
		t.Fatalf("local primary: chat_route_configured = %v, want true", got["chat_route_configured"])
	}
}
