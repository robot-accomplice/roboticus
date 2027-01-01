package turndiag

import (
	"testing"

	"roboticus/internal/pipeline/guards"
)

// finishAttempt drives the recorder through one model attempt the way the
// inference observer does: a model_attempt_started (which the recorder annotates
// with the current model_call_purpose) followed by a model_attempt_finished
// carrying the token usage. It returns nothing; assertions read RetryTokenSpend.
func finishAttempt(r *TurnDiagnosticsRecorder, tokensIn, tokensOut int) {
	r.RecordEvent("model_attempt_started", "ok", "", "", map[string]any{
		"provider": "test",
		"model":    "test-model",
	})
	r.RecordEvent("model_attempt_finished", "ok", "", "", map[string]any{
		"tokens_in":  tokensIn,
		"tokens_out": tokensOut,
	})
}

// TestRetryTokenSpend_CountsOnlyRetryPurposeAttempts pins that the per-turn retry
// token spend accumulates ONLY for retry-cycle attempts (guard repair, verifier
// repair, provider fallback) and excludes the initial answer and in-answer
// multi-step follow-ups. The ceiling must gate retry spend, not total turn spend.
func TestRetryTokenSpend_CountsOnlyRetryPurposeAttempts(t *testing.T) {
	r := NewTurnDiagnosticsRecorder("s", "t", "test")

	// Initial answer attempt — not a retry, must not count.
	finishAttempt(r, 1000, 200)
	if got := r.RetryTokenSpend(); got != 0 {
		t.Fatalf("initial answer counted as retry spend: %d, want 0", got)
	}

	// A multi-step follow-up within the same answer — also not a retry.
	finishAttempt(r, 500, 100)
	if got := r.RetryTokenSpend(); got != 0 {
		t.Fatalf("multi-step follow-up counted as retry spend: %d, want 0", got)
	}

	// Now a guard retry is scheduled; the next attempt is a guard_repair.
	r.RecordEvent("guard_retry_scheduled", "error", "", "", nil)
	finishAttempt(r, 800, 150)
	if got := r.RetryTokenSpend(); got != 950 {
		t.Fatalf("guard repair retry spend = %d, want 950", got)
	}

	// A second repair cycle adds to the same per-turn accumulator, not a fresh one:
	// the ceiling caps the whole turn's retry spend.
	r.RecordEvent("guard_retry_scheduled", "error", "", "", nil)
	finishAttempt(r, 400, 50)
	if got := r.RetryTokenSpend(); got != 1400 {
		t.Fatalf("second repair retry spend = %d, want 1400", got)
	}
}

// TestGuardRetryDecisionWithCostCeiling_UnderCeilingProceeds pins that retries
// below the ceiling proceed exactly as the normal after-progress decision: the
// ceiling is a fail-closed cap, not a blanket suppressor.
func TestGuardRetryDecisionWithCostCeiling_UnderCeilingProceeds(t *testing.T) {
	r := NewTurnDiagnosticsRecorder("s", "t", "test")
	r.RecordEvent("guard_retry_scheduled", "error", "", "", nil)
	finishAttempt(r, defaultPerTurnRetryTokenCeiling/4, 0)

	decide := GuardRetryDecisionWithCostCeiling(r)
	// No execution progress yet => the normal decision allows the retry.
	disp := decide(guards.ApplyResult{RetryRequested: true, Violations: []string{"output_contract"}}, &guards.GuardContext{})
	if !disp.Allow {
		t.Fatalf("under-ceiling retry must proceed, got Allow=false reason=%q", disp.Reason)
	}
}

// TestGuardRetryDecisionWithCostCeiling_OverCeilingFailsClosed pins the Rule-7
// fail-closed behavior: once the per-turn retry token spend reaches the ceiling,
// the next retry is refused (Allow=false) regardless of the normal decision, and
// the breach is surfaced as a turn_diagnostic_event.
func TestGuardRetryDecisionWithCostCeiling_OverCeilingFailsClosed(t *testing.T) {
	r := NewTurnDiagnosticsRecorder("s", "t", "test")
	r.RecordEvent("guard_retry_scheduled", "error", "", "", nil)
	finishAttempt(r, defaultPerTurnRetryTokenCeiling, 1) // at/over ceiling

	decide := GuardRetryDecisionWithCostCeiling(r)
	disp := decide(guards.ApplyResult{RetryRequested: true, Violations: []string{"output_contract"}}, &guards.GuardContext{})
	if disp.Allow {
		t.Fatal("over-ceiling retry must fail closed (Allow=false)")
	}
	if disp.Reason == "" {
		t.Fatal("fail-closed disposition must carry a reason")
	}

	_, events := r.Finish("")
	found := false
	for _, ev := range events {
		if ev.Type == "retry_token_ceiling_breached" {
			found = true
			if got, _ := ev.Details["retry_stage"].(string); got != "guard" {
				t.Fatalf("breach event retry_stage = %q, want guard", got)
			}
			if got := DiagnosticToInt(ev.Details["ceiling"]); got != defaultPerTurnRetryTokenCeiling {
				t.Fatalf("breach event ceiling = %d, want %d", got, defaultPerTurnRetryTokenCeiling)
			}
		}
	}
	if !found {
		t.Fatal("over-ceiling breach must surface a retry_token_ceiling_breached diagnostic event")
	}
}

// TestRetryTokenCeilingBreached_NilRecorderNeverBreaches pins that the gate is a
// no-op without diagnostics (no spend is observable), so non-diagnostic contexts
// behave exactly as before.
func TestRetryTokenCeilingBreached_NilRecorderNeverBreaches(t *testing.T) {
	if retryTokenCeilingBreached(nil) {
		t.Fatal("nil recorder must never breach the ceiling")
	}
}
