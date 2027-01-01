// Code organization: test file split from turn_diagnostics_test.go by responsibility (~500-line cap).
package turndiag

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

func TestStoreTurnDiagnostics_DerivesInterpretiveNarratives(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-derived", "api")
	dr.SetSummaryField("status", "degraded")
	dr.SetSummaryField("final_provider", "moonshot")
	dr.SetSummaryField("final_model", "kimi-k2-turbo-preview")
	dr.SetSummaryField("user_narrative", "The system is collecting evidence about request size, retries, and model behavior for this turn.")
	dr.SetSummaryField("operator_narrative", "Turn diagnostics active: request-shape, fallback, and provider-attempt facts are being recorded.")
	dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
		"provider": "moonshot",
		"model":    "kimi-k2-turbo-preview",
	})
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now().Add(-10*time.Millisecond), "", map[string]any{
		"provider": "moonshot",
		"model":    "kimi-k2-turbo-preview",
	})
	dr.IncrementSummaryCounter("guard_retry_count", 1)
	dr.RecordEvent("guard_retry_scheduled", "error", "", "", map[string]any{
		"violations":   []string{"non_repetition_v2"},
		"retry_reason": "response repeats previous assistant message",
	})
	dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
		"provider": "moonshot",
		"model":    "kimi-k2-turbo-preview",
	})
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now().Add(-5*time.Millisecond), "", map[string]any{
		"provider": "moonshot",
		"model":    "kimi-k2-turbo-preview",
	})
	sink.Flush(context.Background(), dr)

	var userNarrative, operatorNarrative string
	if err := store.QueryRowContext(context.Background(),
		`SELECT user_narrative, operator_narrative FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-derived",
	).Scan(&userNarrative, &operatorNarrative); err != nil {
		t.Fatalf("query narratives: %v", err)
	}
	if strings.Contains(strings.ToLower(userNarrative), "collecting evidence") {
		t.Fatalf("user_narrative stayed boilerplate: %q", userNarrative)
	}
	if !strings.Contains(userNarrative, "first attempt succeeded") {
		t.Fatalf("user_narrative = %q, want interpretive retry conclusion", userNarrative)
	}
	if !strings.Contains(operatorNarrative, "guard=non_repetition_v2") {
		t.Fatalf("operator_narrative = %q, want guard attribution", operatorNarrative)
	}
}

func TestStoreTurnDiagnostics_DerivesRecoveredGuardDiagnosis(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-guard-recovered", "api")
	dr.SetSummaryField("status", "degraded")
	dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
		"provider": "openrouter",
		"model":    "openai/gpt-4o-mini",
	})
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now().Add(-10*time.Millisecond), "", map[string]any{
		"provider": "openrouter",
		"model":    "openai/gpt-4o-mini",
	})
	dr.IncrementSummaryCounter("guard_retry_count", 1)
	dr.RecordEvent("guard_retry_scheduled", "error", "", "", map[string]any{
		"violations":   []string{"execution_truth"},
		"retry_reason": "omitted concrete inspection results from final answer",
	})
	dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
		"provider": "openrouter",
		"model":    "openai/gpt-4o-mini",
	})
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now().Add(-5*time.Millisecond), "", map[string]any{
		"provider": "openrouter",
		"model":    "openai/gpt-4o-mini",
	})
	sink.Flush(context.Background(), dr)

	var diagnosis string
	var confidence float64
	if err := store.QueryRowContext(context.Background(),
		`SELECT primary_diagnosis, diagnosis_confidence FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-guard-recovered",
	).Scan(&diagnosis, &confidence); err != nil {
		t.Fatalf("query diagnosis: %v", err)
	}
	if diagnosis != "guard_retry_recovered" {
		t.Fatalf("primary_diagnosis = %q, want guard_retry_recovered", diagnosis)
	}
	if confidence < 0.8 {
		t.Fatalf("diagnosis_confidence = %.2f, want >= 0.8", confidence)
	}
}

func TestStoreTurnDiagnostics_DerivesNoProgressTerminationNarrative(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-no-progress", "api")
	dr.SetSummaryField("status", "degraded")
	dr.SetSummaryField("final_provider", "moonshot")
	dr.SetSummaryField("final_model", "kimi-k2-turbo-preview")
	dr.SetSummaryField("user_narrative", "The system is collecting evidence about request size, retries, and model behavior for this turn.")
	dr.SetSummaryField("operator_narrative", "Turn diagnostics active: request-shape, fallback, and provider-attempt facts are being recorded.")
	dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
		"provider": "moonshot",
		"model":    "kimi-k2-turbo-preview",
	})
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now().Add(-10*time.Millisecond), "", map[string]any{
		"provider": "moonshot",
		"model":    "kimi-k2-turbo-preview",
	})
	dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
		"provider": "moonshot",
		"model":    "kimi-k2-turbo-preview",
	})
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now().Add(-5*time.Millisecond), "", map[string]any{
		"provider": "moonshot",
		"model":    "kimi-k2-turbo-preview",
	})
	dr.RecordEvent("loop_terminated", "error", "", "", map[string]any{
		"reason_code": "same_route_no_progress",
		"route":       "moonshot/kimi-k2-turbo-preview",
	})
	sink.Flush(context.Background(), dr)

	var userNarrative, operatorNarrative string
	if err := store.QueryRowContext(context.Background(),
		`SELECT user_narrative, operator_narrative FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-no-progress",
	).Scan(&userNarrative, &operatorNarrative); err != nil {
		t.Fatalf("query narratives: %v", err)
	}
	if !strings.Contains(strings.ToLower(userNarrative), "same-route attempts") {
		t.Fatalf("user_narrative = %q, want no-progress interpretation", userNarrative)
	}
	if !strings.Contains(operatorNarrative, "termination_cause=same_route_no_progress") {
		t.Fatalf("operator_narrative = %q, want termination cause", operatorNarrative)
	}
}

func TestStoreTurnDiagnostics_DerivesReplaySuppressionNarrative(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-replay", "api")
	dr.SetSummaryField("status", "ok")
	dr.SetSummaryField("final_provider", "moonshot")
	dr.SetSummaryField("final_model", "kimi-k2-turbo-preview")
	dr.SetSummaryField("user_narrative", "The system is collecting evidence about request size, retries, and model behavior for this turn.")
	dr.SetSummaryField("operator_narrative", "Turn diagnostics active: request-shape, fallback, and provider-attempt facts are being recorded.")
	dr.IncrementSummaryCounter("replay_suppression_count", 1)
	dr.RecordEvent("tool_call_replay_suppressed", "warning", "", "", map[string]any{
		"tool_name":          "obsidian_write",
		"protected_resource": "note.md",
		"reason":             "a prior successful execution already mutated note.md in this turn",
	})
	sink.Flush(context.Background(), dr)

	var replaySuppressions int
	var userNarrative, operatorNarrative string
	if err := store.QueryRowContext(context.Background(),
		`SELECT replay_suppression_count, user_narrative, operator_narrative FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-replay",
	).Scan(&replaySuppressions, &userNarrative, &operatorNarrative); err != nil {
		t.Fatalf("query replay summary: %v", err)
	}
	if replaySuppressions != 1 {
		t.Fatalf("replay_suppression_count = %d, want 1", replaySuppressions)
	}
	if !strings.Contains(strings.ToLower(userNarrative), "suppressed") || !strings.Contains(userNarrative, "note.md") {
		t.Fatalf("user_narrative = %q, want replay suppression explanation", userNarrative)
	}
	if !strings.Contains(operatorNarrative, "replay_suppressions=1") {
		t.Fatalf("operator_narrative = %q, want replay_suppressions=1", operatorNarrative)
	}
}

func TestStoreTurnDiagnostics_DerivesExploratoryToolChurnNarrative(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-exploration", "api")
	dr.SetSummaryField("status", "degraded")
	dr.SetSummaryField("final_provider", "moonshot")
	dr.SetSummaryField("final_model", "kimi-k2-turbo-preview")
	dr.SetSummaryField("user_narrative", "The system is collecting evidence about request size, retries, and model behavior for this turn.")
	dr.SetSummaryField("operator_narrative", "Turn diagnostics active: request-shape, fallback, and provider-attempt facts are being recorded.")
	dr.RecordEvent("loop_terminated", "error", "", "", map[string]any{
		"reason_code":        "exploratory_tool_churn",
		"tool_name":          "search_memories",
		"exploration_streak": 4,
	})
	sink.Flush(context.Background(), dr)

	var userNarrative, operatorNarrative string
	if err := store.QueryRowContext(context.Background(),
		`SELECT user_narrative, operator_narrative FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-exploration",
	).Scan(&userNarrative, &operatorNarrative); err != nil {
		t.Fatalf("query narratives: %v", err)
	}
	if !strings.Contains(strings.ToLower(userNarrative), "gather context without taking action") {
		t.Fatalf("user_narrative = %q, want exploratory churn interpretation", userNarrative)
	}
	if !strings.Contains(operatorNarrative, "termination_cause=exploratory_tool_churn") {
		t.Fatalf("operator_narrative = %q, want exploratory churn cause", operatorNarrative)
	}
	if !strings.Contains(operatorNarrative, "blocked_tool=search_memories") {
		t.Fatalf("operator_narrative = %q, want blocked tool", operatorNarrative)
	}
}

func TestStoreTurnDiagnostics_DerivesAppliedLearningAndReuseNarrative(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-learning", "api")
	dr.SetSummaryField("status", "ok")
	dr.SetSummaryField("final_provider", "moonshot")
	dr.SetSummaryField("final_model", "kimi-k2-turbo-preview")
	dr.SetSummaryField("user_narrative", "The system is collecting evidence about request size, retries, and model behavior for this turn.")
	dr.SetSummaryField("operator_narrative", "Turn diagnostics active: request-shape, fallback, and provider-attempt facts are being recorded.")
	dr.RecordEvent("applied_learning_retrieval_planned", "ok", "", "", map[string]any{
		"retrieval_decision":    "used",
		"required_memory_tiers": []string{"procedural", "episodic"},
		"outcome_scope":         []string{"success", "failure", "partial"},
	})
	dr.RecordEvent("procedural_learning_captured", "ok", "", "", map[string]any{
		"promotion_state":       "captured_only",
		"pattern_count":         2,
		"success_pattern_count": 1,
		"failure_pattern_count": 1,
	})
	sink.Flush(context.Background(), dr)

	var userNarrative, operatorNarrative string
	if err := store.QueryRowContext(context.Background(),
		`SELECT user_narrative, operator_narrative FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-learning",
	).Scan(&userNarrative, &operatorNarrative); err != nil {
		t.Fatalf("query narratives: %v", err)
	}
	if !strings.Contains(strings.ToLower(userNarrative), "consulted prior procedural experience") {
		t.Fatalf("user_narrative = %q, want applied-learning explanation", userNarrative)
	}
	if !strings.Contains(strings.ToLower(userNarrative), "captured 2 reusable outcome pattern") {
		t.Fatalf("user_narrative = %q, want reusable outcome explanation", userNarrative)
	}
	if !strings.Contains(operatorNarrative, "applied_learning=used") {
		t.Fatalf("operator_narrative = %q, want applied_learning marker", operatorNarrative)
	}
	if !strings.Contains(operatorNarrative, "learning_scope=success,failure,partial") {
		t.Fatalf("operator_narrative = %q, want learning scope", operatorNarrative)
	}
	if !strings.Contains(operatorNarrative, "learning_promotion=captured_only") {
		t.Fatalf("operator_narrative = %q, want learning promotion state", operatorNarrative)
	}
	if !strings.Contains(operatorNarrative, "outcome_patterns=2") {
		t.Fatalf("operator_narrative = %q, want outcome pattern count", operatorNarrative)
	}
}

func TestStoreTurnDiagnostics_DerivesToolCallNormalizationNarrative(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-normalized-call", "api")
	dr.SetSummaryField("status", "ok")
	dr.SetSummaryField("final_provider", "openrouter")
	dr.SetSummaryField("final_model", "ai21/jamba-large-1.7")
	dr.SetSummaryField("user_narrative", "The system is collecting evidence about request size, retries, and model behavior for this turn.")
	dr.SetSummaryField("operator_narrative", "Turn diagnostics active: request-shape, fallback, and provider-attempt facts are being recorded.")
	dr.RecordEvent("tool_call_normalized", "warning", "", "", map[string]any{
		"tool_name":   "query_table",
		"transformer": "embedded_json_object",
		"fidelity":    "repaired",
	})
	sink.Flush(context.Background(), dr)

	var userNarrative, operatorNarrative string
	if err := store.QueryRowContext(context.Background(),
		`SELECT user_narrative, operator_narrative FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-normalized-call",
	).Scan(&userNarrative, &operatorNarrative); err != nil {
		t.Fatalf("query narratives: %v", err)
	}
	if !strings.Contains(strings.ToLower(userNarrative), "repaired malformed query_table arguments") {
		t.Fatalf("user_narrative = %q, want normalization interpretation", userNarrative)
	}
	if !strings.Contains(operatorNarrative, "normalizer=embedded_json_object") {
		t.Fatalf("operator_narrative = %q, want normalizer marker", operatorNarrative)
	}
}

func TestStoreTurnDiagnostics_DerivesRejectedMalformedToolCallNarrative(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-rejected-call", "api")
	dr.SetSummaryField("status", "degraded")
	dr.SetSummaryField("final_provider", "openrouter")
	dr.SetSummaryField("final_model", "ai21/jamba-large-1.7")
	dr.SetSummaryField("user_narrative", "The system is collecting evidence about request size, retries, and model behavior for this turn.")
	dr.SetSummaryField("operator_narrative", "Turn diagnostics active: request-shape, fallback, and provider-attempt facts are being recorded.")
	dr.RecordEvent("tool_call_normalization_failed", "error", "", "", map[string]any{
		"tool_name":   "query_table",
		"disposition": "no_qualified_transformer",
		"reason":      "no qualified tool-call argument transformer for malformed structured input",
	})
	sink.Flush(context.Background(), dr)

	var userNarrative, operatorNarrative string
	if err := store.QueryRowContext(context.Background(),
		`SELECT user_narrative, operator_narrative FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-rejected-call",
	).Scan(&userNarrative, &operatorNarrative); err != nil {
		t.Fatalf("query narratives: %v", err)
	}
	if !strings.Contains(strings.ToLower(userNarrative), "rejected a malformed query_table call before execution") {
		t.Fatalf("user_narrative = %q, want rejection interpretation", userNarrative)
	}
	if !strings.Contains(operatorNarrative, "normalization=no_qualified_transformer") {
		t.Fatalf("operator_narrative = %q, want normalization disposition", operatorNarrative)
	}
}

func TestDeriveInterpretiveDiagnosticsSummary_ClassifiesMemoryYieldError(t *testing.T) {
	summary := TurnDiagnosticSummary{
		Status:            StatusDegraded,
		UserNarrative:     "Already populated user narrative.",
		OperatorNarrative: "status=degraded; attempts=5; route=llama-cpp/qwen3-30b-a3b",
	}
	events := []TurnDiagnosticEvent{
		{Type: "context_memory_yielded", Status: StatusError},
	}
	got := DeriveInterpretiveDiagnosticsSummary(summary, events)
	if got.PrimaryDiagnosis != "context_budget_exhausted" {
		t.Fatalf("PrimaryDiagnosis = %q, want context_budget_exhausted", got.PrimaryDiagnosis)
	}
	if got.DiagnosisConfidence < 0.8 {
		t.Fatalf("DiagnosisConfidence = %.2f, want >= 0.8", got.DiagnosisConfidence)
	}
}
