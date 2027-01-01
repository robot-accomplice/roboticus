package modelbench

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// A turn whose record retention has deleted is not a turn that called no tools.
//
// Each exercise turn runs in its own fresh session. Hygiene expires that session after 7 dormant
// days and later reaps it with its turns and tool_calls. The ledger read then found zero rows and
// reported LedgerConsulted=true, which the grader reads as "the model called no tools": a missing
// record read as a negative result (v1.7.0 premortem, RESOURCE station, finding 4).
func TestTurnToolEvidenceFromStore_AReapedTurnIsNotATurnWithoutTools(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	reaped := TurnToolEvidenceFromStore(ctx, store, "turn-reaped-by-retention")
	if !reaped.LedgerReaped {
		t.Error("a turn with no turns row must be reported as reaped")
	}
	if reaped.LedgerConsulted {
		t.Error("a reaped ledger was reported as consulted, so the grader reads it as 'no tools were called'")
	}

	// The real negative stays a negative: a turn that exists and called nothing.
	const sid, tid = "sess-live", "turn-live"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'benchmark', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, tid, sid); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	live := TurnToolEvidenceFromStore(ctx, store, tid)
	if live.LedgerReaped || !live.LedgerConsulted || live.ToolAttempted {
		t.Errorf("an existing turn with no tool calls must read as consulted and tool-free, got %+v", live)
	}
}

// `models rescore` must not regrade a row whose evidence retention has deleted. The row was graded
// live with its ledger present; regrading it without that ledger grades it on less evidence, and
// the write is an in-place UPDATE with no prior value. At default retention this arms for scoped
// runs from about 2026-10-27 (v1.7.0 premortem, finding 4).
func TestRescoreExerciseResults_KeepsTheGradeWhenTheEvidenceWasReaped(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	var prompt llm.ExercisePrompt
	for _, p := range llm.ExerciseMatrix {
		if p.Intent == llm.IntentToolUse {
			prompt = p
			break
		}
	}
	if prompt.Prompt == "" {
		t.Fatal("FIXTURE DRIFT: the exercise matrix has no TOOL_USE prompt")
	}
	if err := db.InsertExerciseResult(ctx, store, db.ExerciseResultRow{
		ID:          db.NewID(),
		RunID:       "run-reaped",
		TurnID:      "turn-reaped-by-retention",
		Model:       "test/model",
		IntentClass: prompt.Intent.String(),
		Complexity:  prompt.Complexity.String(),
		Prompt:      prompt.Prompt,
		Content:     "The query returned 310 rows from the sessions table.",
		Quality:     0.9,
		Passed:      true,
		ResultClass: string(llm.ExerciseOutcomeCleanPass),
	}); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	res, err := RescoreExerciseResults(ctx, store, RescoreRequest{DryRun: false})
	if err != nil {
		t.Fatalf("rescore: %v", err)
	}
	if res.EvidenceReaped != 1 {
		t.Errorf("EvidenceReaped = %d, want 1: the operator must be told how many rows were kept for this reason", res.EvidenceReaped)
	}
	var quality float64
	var passed bool
	if err := store.QueryRowContext(ctx,
		`SELECT quality, passed FROM exercise_results WHERE run_id = 'run-reaped'`).Scan(&quality, &passed); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if quality != 0.9 || !passed {
		t.Errorf("the reaped row was regraded to quality %.2f passed=%v; its original grade must survive", quality, passed)
	}
}
