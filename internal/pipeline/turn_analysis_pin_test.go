package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

type fakeMaintenanceLLM struct {
	maintModel string
	gotModel   string
	gotRole    string
}

func (f *fakeMaintenanceLLM) MaintenanceModel() string { return f.maintModel }

func (f *fakeMaintenanceLLM) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	f.gotModel = req.Model
	f.gotRole = req.AgentRole
	return &llm.Response{Content: "analysis prose", Model: req.Model}, nil
}

// TestAnalyzeRecordedTurn_PinsMaintenanceModel: the off-pipeline turn-analysis
// diagnostic must execute on the configured LOCAL maintenance route (RCA CC-4) and
// never let the complexity router re-decide per call. WHY: a cloud model in the router
// pool would otherwise let this background diagnostic drift to cloud — the 47k
// gpt-4o-mini distillation flood the RCA traced to context-free callers.
func TestAnalyzeRecordedTurn_PinsMaintenanceModel(t *testing.T) {
	fake := &fakeMaintenanceLLM{maintModel: "bundled-llama.cpp/bundled-local"}
	AnalyzeRecordedTurn(context.Background(), &TurnData{TurnID: "t1"}, fake)
	if fake.gotModel != "bundled-llama.cpp/bundled-local" {
		t.Fatalf("turn-analysis outbound Model = %q, want the pinned maintenance model", fake.gotModel)
	}
	if fake.gotRole != "subagent" {
		t.Fatalf("turn-analysis AgentRole = %q, want subagent (maintenance caller, not orchestrator)", fake.gotRole)
	}
}
