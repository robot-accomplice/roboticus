// Code organization: test file split from turn_diagnostics_test.go by responsibility (~500-line cap).
package turndiag

import (
	"testing"
	"time"
)

func TestTurnDiagnosticsRecorder_LivenessSnapshotDistinguishesRetryChurn(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-3", "telegram")
	dr.RecordEvent("model_attempt_started", "running",
		"starting inference attempt", "", map[string]any{
			"provider": "ollama",
			"model":    "qwen2.5:32b",
		},
	)
	first := dr.LivenessSnapshot("inference", 40*time.Second)
	if first.Phase != "initial_model_call_wait" {
		t.Fatalf("first phase = %q, want initial_model_call_wait", first.Phase)
	}
	if first.Scope != "model_attempt" {
		t.Fatalf("first scope = %q, want model_attempt", first.Scope)
	}

	dr.RecordTimedEvent("model_attempt_finished", "ok",
		"inference attempt succeeded", "", time.Now().Add(-2*time.Second), "", map[string]any{
			"provider": "ollama",
			"model":    "gemma4",
		},
	)
	dr.RecordEvent("guard_retry_scheduled", "error", "guard requested retry", "", nil)
	dr.RecordEvent("model_attempt_started", "running",
		"starting inference attempt", "", map[string]any{
			"provider": "openrouter",
			"model":    "openai/gpt-4o-mini",
		},
	)
	retry := dr.LivenessSnapshot("inference", 95*time.Second)
	if retry.Phase != "retry_model_call_wait" {
		t.Fatalf("retry phase = %q, want retry_model_call_wait", retry.Phase)
	}
	if retry.Message != "waiting on the current retry model call after an earlier model call completed" {
		t.Fatalf("retry message = %q", retry.Message)
	}
	if retry.Details["retry_kind"] != "guard" {
		t.Fatalf("retry_kind = %v, want guard", retry.Details["retry_kind"])
	}
	if retry.Details["model_call_purpose"] != "guard_repair" {
		t.Fatalf("model_call_purpose = %v, want guard_repair", retry.Details["model_call_purpose"])
	}
	if got, ok := retry.Details["running_for_ms"].(int64); !ok || got >= int64((10*time.Second)/time.Millisecond) {
		t.Fatalf("running_for_ms = %v (%T), want active attempt duration below stage duration", retry.Details["running_for_ms"], retry.Details["running_for_ms"])
	}

	dr.RecordTimedEvent("model_attempt_finished", "ok",
		"inference attempt succeeded", "", time.Now().Add(-1*time.Second), "", map[string]any{
			"provider": "openrouter",
			"model":    "openai/gpt-4o-mini",
		},
	)
	post := dr.LivenessSnapshot("inference", 105*time.Second)
	if post.Phase != "verification_or_guard_recovery" {
		t.Fatalf("post phase = %q, want verification_or_guard_recovery", post.Phase)
	}
	if post.Scope != "post_attempt_recovery" {
		t.Fatalf("post scope = %q, want post_attempt_recovery", post.Scope)
	}
}

func TestTurnDiagnosticsRecorder_LivenessSnapshotDoesNotInferRetryFromMultipleAttempts(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-multistep", "web")
	dr.RecordEvent("model_attempt_started", "running",
		"starting inference attempt", "", map[string]any{
			"provider": "ollama",
			"model":    "phi4-mini:latest",
		},
	)
	dr.RecordTimedEvent("model_attempt_finished", "ok",
		"inference attempt succeeded", "", time.Now().Add(-2*time.Second), "", map[string]any{
			"provider": "ollama",
			"model":    "phi4-mini:latest",
		},
	)
	dr.RecordEvent("model_attempt_started", "running",
		"starting inference attempt", "", map[string]any{
			"provider": "ollama",
			"model":    "phi4-mini:latest",
		},
	)

	snap := dr.LivenessSnapshot("inference", 45*time.Second)
	if snap.Phase != "multi_step_model_call_wait" {
		t.Fatalf("phase = %q, want multi_step_model_call_wait", snap.Phase)
	}
	if snap.Message != "waiting on a later model call in the same turn" {
		t.Fatalf("message = %q", snap.Message)
	}
	if _, ok := snap.Details["retry_kind"]; ok {
		t.Fatalf("retry_kind should be absent for non-retry multi-step attempts: %#v", snap.Details)
	}
	if snap.Details["model_call_purpose"] != "multi_step_followup" {
		t.Fatalf("model_call_purpose = %v, want multi_step_followup", snap.Details["model_call_purpose"])
	}
}

func TestDiagnosticsStatusFromEvents_IgnoresAdvisoryStageLivenessWarning(t *testing.T) {
	events := []TurnDiagnosticEvent{
		{Type: "model_attempt_started", Status: "running"},
		{Type: "stage_liveness_warning", Status: "error"},
		{Type: "model_attempt_finished", Status: "ok"},
		{Type: "response_finalized", Status: "ok"},
	}

	status := diagnosticsStatusFromEvents(events)
	if status != "ok" {
		t.Fatalf("status = %q, want ok", status)
	}
}

func TestDiagnosticsStatusFromEvents_CleanGuardRetryRecoveryIsOK(t *testing.T) {
	events := []TurnDiagnosticEvent{
		{Type: "model_attempt_started", Status: "running"},
		{Type: "model_attempt_finished", Status: "ok"},
		{
			Type:   "guard_retry_scheduled",
			Status: "error",
			Details: map[string]any{
				"violations":   []string{"false_capability_denial"},
				"retry_reason": "falsely denied capability despite selected tool surface",
			},
		},
		{Type: "model_attempt_started", Status: "running"},
		{Type: "model_attempt_finished", Status: "ok"},
		{
			Type:   "response_finalized",
			Status: "ok",
			Details: map[string]any{
				"guard_violations": []string{},
			},
		},
	}

	status := diagnosticsStatusFromEvents(events)
	if status != "ok" {
		t.Fatalf("status = %q, want ok", status)
	}

	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-recovered", "telegram")
	dr.SetSummaryField("status", "degraded")
	for _, ev := range events {
		dr.RecordEvent(ev.Type, ev.Status, "", "", ev.Details)
	}
	summary, _, ok := dr.SnapshotForFlush("")
	if !ok {
		t.Fatal("expected diagnostics snapshot")
	}
	if summary.Status != "ok" {
		t.Fatalf("snapshot status = %q, want ok", summary.Status)
	}
}

func TestDiagnosticsStatusFromEvents_UnresolvedGuardRetryStaysDegraded(t *testing.T) {
	events := []TurnDiagnosticEvent{
		{Type: "model_attempt_started", Status: "running"},
		{Type: "model_attempt_finished", Status: "ok"},
		{
			Type:   "guard_retry_scheduled",
			Status: "error",
			Details: map[string]any{
				"violations": []string{"false_capability_denial"},
			},
		},
		{
			Type:   "response_finalized",
			Status: "ok",
			Details: map[string]any{
				"guard_violations": []string{"false_capability_denial"},
			},
		},
	}

	status := diagnosticsStatusFromEvents(events)
	if status != "degraded" {
		t.Fatalf("status = %q, want degraded", status)
	}
}

// TestPipelineRun_PersistsVerifierDiagnosticsAgainstTurnRecord lived here. It drove a real
// pipeline run and asserted verifier_retry_count == 1, which can no longer happen: the
// verifier pass is deleted, so nothing emits verifier_retry_scheduled on a live turn.
