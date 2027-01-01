package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/turndiag"
)

// Fix 5 (loyd, 2026-11-18). A 132 s model call (4,359 in, 18 out) ran in the
// same turn as the answer, but its cost row had no turn_id. Only the inference
// stage attached the turn id to ctx, so decomposition, classification and the
// judges ran without it. The turn id must be on ctx from the moment the turn
// exists, so every later model call is tied to its turn.
func TestStageTurnCreation_ReturnsCtxWithTurnID(t *testing.T) {
	p, pc := newBotCommandFixture(t)
	pc.input.TurnID = "turn-554ea9c0"

	ctx := p.stageTurnCreation(context.Background(), pc)

	if got := core.TurnIDFromCtx(ctx); got != "turn-554ea9c0" {
		t.Fatalf("ctx turn id = %q, want turn-554ea9c0: model calls after turn creation would write cost rows with no turn_id", got)
	}
}

// Fix 5. The pre-inference estimate read 2,114 tokens for a prompt the provider
// measured at about 10.3k, because the estimate counts session messages and
// tool schemas only. The turn record must put the measured first-attempt size
// next to the estimate and name the scope, so nobody reads the estimate as the
// real prompt size again.
func TestPromptEstimateCheck_RecordsMeasuredSizeAgainstEstimate(t *testing.T) {
	dr := turndiag.NewTurnDiagnosticsRecorder("sess", "turn-554ea9c0", "test")
	dr.SetSummaryField("request_assembled_tokens", 2114)
	// Two attempts: the first-attempt size is the one the estimate predicts.
	dr.RecordEvent("model_attempt_finished", "rejected", "", "", map[string]any{"tokens_in": 10312, "tokens_out": 18})
	dr.RecordEvent("model_attempt_finished", "ok", "", "", map[string]any{"tokens_in": 10500, "tokens_out": 40})

	recordPromptEstimateCheck(dr)

	_, events := dr.Finish("ok")
	var found *turndiag.TurnDiagnosticEvent
	for i := range events {
		if events[i].Type == "prompt_estimate_checked" {
			found = &events[i]
		}
	}
	if found == nil {
		t.Fatal("no prompt_estimate_checked event: the estimate gap stays invisible")
	}
	d := found.Details
	if turndiag.DiagnosticToInt(d["estimate_tokens"]) != 2114 || turndiag.DiagnosticToInt(d["actual_prompt_tokens"]) != 10312 {
		t.Fatalf("estimate/actual = %v/%v, want 2114/10312 (first attempt, not the sum or the last)", d["estimate_tokens"], d["actual_prompt_tokens"])
	}
	if turndiag.DiagnosticToInt(d["unestimated_tokens"]) != 10312-2114 {
		t.Fatalf("unestimated_tokens = %v", d["unestimated_tokens"])
	}
	if d["estimate_scope"] == "" || d["estimate_scope"] == nil {
		t.Fatal("event does not name what the estimate excludes")
	}
}

// No provider count means nothing to compare: record no event rather than a
// comparison against zero.
func TestPromptEstimateCheck_NoAttemptNoEvent(t *testing.T) {
	dr := turndiag.NewTurnDiagnosticsRecorder("sess", "turn-x", "test")
	dr.SetSummaryField("request_assembled_tokens", 2114)
	recordPromptEstimateCheck(dr)
	_, events := dr.Finish("ok")
	for _, e := range events {
		if e.Type == "prompt_estimate_checked" {
			t.Fatal("recorded a comparison with no measured prompt size")
		}
	}
}
