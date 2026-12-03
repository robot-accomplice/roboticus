package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/guards"
	"kopos/testutil"
)

func TestStoreTurnDiagnostics_PersistsRecorderOnce(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-1", "telegram")
	dr.RecordEvent("fallback_triggered", "error",
		"primary model failed and fallback was used",
		"The system had to switch models for this turn.",
		map[string]any{"reason_code": "provider_timeout"},
	)

	pipe.storeTurnDiagnostics(context.Background(), dr)
	pipe.storeTurnDiagnostics(context.Background(), dr)

	var summaryCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostics WHERE turn_id = ?`, "turn-1",
	).Scan(&summaryCount); err != nil {
		t.Fatalf("count turn_diagnostics: %v", err)
	}
	if summaryCount != 1 {
		t.Fatalf("turn_diagnostics rows = %d, want 1", summaryCount)
	}

	var eventCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ?`, "turn-1",
	).Scan(&eventCount); err != nil {
		t.Fatalf("count turn_diagnostic_events: %v", err)
	}
	if eventCount != 1 {
		t.Fatalf("turn_diagnostic_events rows = %d, want 1", eventCount)
	}

	pipe.storeTurnDiagnostics(context.Background(), dr)

	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostics WHERE turn_id = ?`, "turn-1",
	).Scan(&summaryCount); err != nil {
		t.Fatalf("recount turn_diagnostics: %v", err)
	}
	if summaryCount != 1 {
		t.Fatalf("turn_diagnostics rows after redundant flush = %d, want 1", summaryCount)
	}
}

func TestStoreTurnDiagnostics_PersistsEvenWhenCallerContextCanceled(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	dr := NewTurnDiagnosticsRecorder("sess-cancel", "turn-cancel", "api")
	dr.RecordEvent("fallback_triggered", "error",
		"primary model failed and fallback was used",
		"The system had to switch models for this turn.",
		map[string]any{"reason_code": "provider_timeout"},
	)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	pipe.storeTurnDiagnostics(ctx, dr)

	var summaryCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostics WHERE turn_id = ?`, "turn-cancel",
	).Scan(&summaryCount); err != nil {
		t.Fatalf("count turn_diagnostics: %v", err)
	}
	if summaryCount != 1 {
		t.Fatalf("turn_diagnostics rows = %d, want 1", summaryCount)
	}
}

func TestPipelineRun_PersistsTaskSynthesisDecisionFacts(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"Here is a short answer.",
	}}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   guards.DefaultGuardChain(),
	})

	cfg := PresetAPI()
	pipe.classifiers.Turn = classify.NewFixedTurnClassifier(questionLeaningTurn)
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	cfg.GuardSet = guards.GuardSetNone

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Why do Go closures capture variables?",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var detailsJSON string
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "task_synthesis_completed",
	).Scan(&detailsJSON); err != nil {
		if err == sql.ErrNoRows {
			t.Fatal("expected task_synthesis_completed event")
		}
		t.Fatalf("query task synthesis event: %v", err)
	}

	var details map[string]any
	if err := json.Unmarshal([]byte(detailsJSON), &details); err != nil {
		t.Fatalf("decode details_json: %v", err)
	}
	if got := details["intent"]; got != "question" {
		t.Fatalf("intent = %v, want question", got)
	}
	if got := details["complexity"]; got != "simple" {
		t.Fatalf("complexity = %v, want simple", got)
	}
	if got := details["turn_weight"]; got != "standard" {
		t.Fatalf("turn_weight = %v, want standard", got)
	}
}

func TestPipelineRun_PersistsAppliedLearningRetrievalPlanEvent(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &sequencedExecutor{responses: []string{
		"Here is a concise response.",
	}}

	pipe := New(PipelineDeps{
		Store:    store,
		Executor: exec,
		Guards:   guards.DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.TaskOperatingState = "test"
	cfg.GuardSet = guards.GuardSetNone

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content: "Set up a canary release workflow for the auth service with rollout and rollback gates.",
		AgentID: "test-agent",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	var turnID string
	if err := store.QueryRowContext(context.Background(),
		`SELECT id FROM turns WHERE session_id = ? ORDER BY created_at DESC LIMIT 1`, outcome.SessionID,
	).Scan(&turnID); err != nil {
		t.Fatalf("query turn id: %v", err)
	}

	var detailsJSON string
	if err := store.QueryRowContext(context.Background(),
		`SELECT details_json FROM turn_diagnostic_events WHERE turn_id = ? AND event_type = ?`,
		turnID, "applied_learning_retrieval_planned",
	).Scan(&detailsJSON); err != nil {
		if err == sql.ErrNoRows {
			t.Fatal("expected applied_learning_retrieval_planned event")
		}
		t.Fatalf("query applied learning event: %v", err)
	}

	if !strings.Contains(detailsJSON, `"retrieval_decision":"used"`) {
		t.Fatalf("details_json = %q, want retrieval_decision=used", detailsJSON)
	}
	if !strings.Contains(detailsJSON, `"retrieval_reason":"applied_learning_uncertainty"`) {
		t.Fatalf("details_json = %q, want applied_learning_uncertainty reason", detailsJSON)
	}
	if !strings.Contains(detailsJSON, `"procedural"`) || !strings.Contains(detailsJSON, `"episodic"`) {
		t.Fatalf("details_json = %q, want procedural + episodic tiers", detailsJSON)
	}
	if !strings.Contains(detailsJSON, `"success"`) || !strings.Contains(detailsJSON, `"failure"`) || !strings.Contains(detailsJSON, `"partial"`) {
		t.Fatalf("details_json = %q, want outcome scope across success/failure/partial", detailsJSON)
	}
}

func TestStoreTurnDiagnostics_UpdatesSummaryAndAppendsEventsAcrossFlushes(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-2", "telegram")
	dr.RecordEvent("context_pressure_assessed", "ok",
		"context pressure assessed before inference",
		"Checked request size before inference.",
		map[string]any{"context_pressure": "high"},
	)
	pipe.storeTurnDiagnostics(context.Background(), dr)

	dr.SetSummaryField("final_model", "openai/gpt-4o-mini")
	dr.SetSummaryField("final_provider", "openrouter")
	dr.IncrementSummaryCounter("fallback_count", 1)
	dr.RecordEvent("fallback_triggered", "error",
		"primary model failed and fallback was used",
		"The system had to switch models for this turn.",
		map[string]any{"reason_code": "provider_timeout"},
	)
	pipe.storeTurnDiagnostics(context.Background(), dr)

	var summaryCount int
	var fallbackCount int
	var finalModel string
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*), COALESCE(MAX(fallback_count), 0), COALESCE(MAX(final_model), '') FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-2",
	).Scan(&summaryCount, &fallbackCount, &finalModel); err != nil {
		t.Fatalf("query updated summary: %v", err)
	}
	if summaryCount != 1 {
		t.Fatalf("turn_diagnostics rows = %d, want 1", summaryCount)
	}
	if fallbackCount != 1 {
		t.Fatalf("fallback_count = %d, want 1", fallbackCount)
	}
	if finalModel != "openai/gpt-4o-mini" {
		t.Fatalf("final_model = %q, want openai/gpt-4o-mini", finalModel)
	}

	var eventCount int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM turn_diagnostic_events WHERE turn_id = ?`, "turn-2",
	).Scan(&eventCount); err != nil {
		t.Fatalf("query updated event count: %v", err)
	}
	if eventCount != 2 {
		t.Fatalf("turn_diagnostic_events rows = %d, want 2", eventCount)
	}
}
