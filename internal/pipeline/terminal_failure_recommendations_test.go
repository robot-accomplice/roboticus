package pipeline

import (
	"encoding/json"
	"errors"
	"testing"

	"roboticus/internal/core"
)

func TestTerminalFailureRecommendations_CreditExhaustedUsesRouteEvidence(t *testing.T) {
	recs := TerminalFailureRecommendations(
		core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrCreditExhausted, "insufficient credits")),
		TurnDiagnosticSummary{FinalProvider: "openrouter", FinalModel: "openai/gpt-4o-mini"},
	)

	if len(recs) != 1 {
		t.Fatalf("recommendations = %d, want 1", len(recs))
	}
	rec := recs[0]
	if rec.Kind != "provider_funding" || rec.Subject != "openrouter/openai/gpt-4o-mini" {
		t.Fatalf("recommendation = %+v, want provider funding for routed model", rec)
	}
	if rec.UserExplanation == "" || rec.OperatorExplanation == "" {
		t.Fatalf("recommendation explanations must be populated: %+v", rec)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(rec.ApplyPayloadJSON), &payload); err != nil {
		t.Fatalf("apply payload is not JSON: %v", err)
	}
	if payload["action"] != "review_provider_billing" {
		t.Fatalf("payload action = %v, want review_provider_billing", payload["action"])
	}
}

func TestTerminalFailureRecommendations_NoModelConfiguredIncludesApplyPayload(t *testing.T) {
	recs := TerminalFailureRecommendations(
		core.WrapError(core.ErrLLM, "inference failed", core.NewError(core.ErrLLM, "no providers available")),
		TurnDiagnosticSummary{},
	)

	if len(recs) != 1 {
		t.Fatalf("recommendations = %d, want 1", len(recs))
	}
	rec := recs[0]
	if rec.Kind != "model_configuration" || rec.ReasonCode != "no_model_configured" {
		t.Fatalf("recommendation = %+v, want model configuration", rec)
	}
	if rec.ApplyPayloadJSON == "" {
		t.Fatal("expected apply payload for model configuration recommendation")
	}
}

func TestTerminalFailureRecommendations_IgnoresUnknownFailure(t *testing.T) {
	recs := TerminalFailureRecommendations(errors.New("some unrelated failure"), TurnDiagnosticSummary{})
	if len(recs) != 0 {
		t.Fatalf("recommendations = %+v, want none", recs)
	}
}

func TestTurnDiagnosticsRecorder_SummarySnapshotDoesNotMarkEventsFlushed(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("s1", "t1", "telegram")
	dr.RecordEvent("turn_failed", "error", "operator", "user", nil)

	summary := dr.SummarySnapshot()
	if summary.TurnID != "t1" {
		t.Fatalf("snapshot turn = %q, want t1", summary.TurnID)
	}
	_, events, ok := dr.SnapshotForFlush("")
	if !ok {
		t.Fatal("expected dirty diagnostics after non-mutating summary snapshot")
	}
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
}
