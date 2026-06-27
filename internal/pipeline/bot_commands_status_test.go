package pipeline

import (
	"context"
	"testing"

	"roboticus/testutil"
)

// TestLatestExecutedModel_ReturnsLastExecutedRoute pins the /status fix
// (status-model-line-config-vs-executing): the Model line must be able to report
// the model that ACTUALLY executed the route, distinct from the configured
// primary. Recorded prod defect: /status showed deepseek (configured/stale)
// while the live route was bundled-chat/bundled-local.
func TestLatestExecutedModel_ReturnsLastExecutedRoute(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})

	dr := NewTurnDiagnosticsRecorder("sess-x", "turn-x", "telegram")
	dr.RecordEvent("model_attempt_finished", "ok", "ok", "ok", nil)
	dr.SetSummaryField("final_provider", "bundled-chat")
	dr.SetSummaryField("final_model", "bundled-local")
	pipe.storeTurnDiagnostics(context.Background(), dr)

	provider, model := latestExecutedModel(context.Background(), store)
	if provider != "bundled-chat" || model != "bundled-local" {
		t.Fatalf("latestExecutedModel = %q/%q, want bundled-chat/bundled-local", provider, model)
	}
}

// TestLatestExecutedModel_EmptyBeforeAnyTurn pins the no-data path: before any
// turn executes, the executing line is omitted rather than fabricated.
func TestLatestExecutedModel_EmptyBeforeAnyTurn(t *testing.T) {
	store := testutil.TempStore(t)
	if p, m := latestExecutedModel(context.Background(), store); p != "" || m != "" {
		t.Fatalf("expected empty executing model before any turn, got %q/%q", p, m)
	}
}
