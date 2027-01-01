package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/testutil"
)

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
