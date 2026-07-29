package db

import (
	"context"
	"encoding/json"
	"testing"
)

// The grader's account of a score must SURVIVE the run that produced it.
//
// exercise_results recorded the score and the response and nothing about how either was reached.
// A stored row saying a TOOL_USE prompt scored 0.49 could not distinguish a missing tool call
// from a phrase list that failed to match the model's wording from a ledger the grader could not
// read at all. Establishing which took a manual join against tool_calls plus six instrumented
// probes, and only worked because the ledger rows themselves happened to survive; had the defect
// been in the grader rather than the read, nothing recorded would have shown it.
//
// ledger_fault is asserted separately from the reasons because it is a different claim. The
// reasons explain a deduction; the fault says the grade rests on signals that were missing rather
// than absent, and that is the difference between a row worth comparing and one that must never
// be used as a baseline.
func TestExerciseResult_PersistsTheGradingRationale(t *testing.T) {
	store, err := Open(t.TempDir() + "/rationale.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	reasons := []string{"no tool call recorded (ledger)", "off-intent response (-0.10)"}
	row := ExerciseResultRow{
		ID: NewID(), RunID: "run-1", Model: "moonshot/kimi-k2.7-coding",
		IntentClass: "TOOL_USE", Complexity: "moderate", Prompt: "how many sessions today?",
		Quality: 0.49, GradingReasons: reasons,
		LedgerFault: "3 tool call(s) unreadable, invisible to grading",
	}
	if err := InsertExerciseResult(ctx, store, row); err != nil {
		t.Fatalf("insert: %v", err)
	}

	var reasonsJSON, fault string
	if err := store.QueryRowContext(ctx,
		`SELECT COALESCE(grading_reasons_json, ''), COALESCE(ledger_fault, '')
		 FROM exercise_results WHERE id = ?`, row.ID).Scan(&reasonsJSON, &fault); err != nil {
		t.Fatalf("read back: %v", err)
	}

	var got []string
	if err := json.Unmarshal([]byte(reasonsJSON), &got); err != nil {
		t.Fatalf("stored reasons are not readable JSON (%q): %v", reasonsJSON, err)
	}
	if len(got) != len(reasons) || got[0] != reasons[0] {
		t.Fatalf("stored reasons = %v, want %v; a recorded score with no recorded rationale "+
			"cannot be argued with after the run", got, reasons)
	}
	if fault != row.LedgerFault {
		t.Fatalf("ledger fault = %q, want %q; without it a row graded on missing evidence is "+
			"indistinguishable from one graded on a model that called no tools", fault, row.LedgerFault)
	}
}

// A clean row leaves both columns NULL rather than storing "null" or "[]" for a reader to
// special-case, so "no rationale recorded" and "rationale recorded as empty" stay distinct.
func TestExerciseResult_CleanRowLeavesRationaleColumnsNull(t *testing.T) {
	store, err := Open(t.TempDir() + "/clean.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	row := ExerciseResultRow{
		ID: NewID(), RunID: "run-2", Model: "m", IntentClass: "CONVERSATION",
		Complexity: "trivial", Prompt: "hi", Quality: 0.98, Passed: true,
	}
	if err := InsertExerciseResult(ctx, store, row); err != nil {
		t.Fatalf("insert: %v", err)
	}
	var reasonsNull, faultNull bool
	if err := store.QueryRowContext(ctx,
		`SELECT grading_reasons_json IS NULL, ledger_fault IS NULL
		 FROM exercise_results WHERE id = ?`, row.ID).Scan(&reasonsNull, &faultNull); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !reasonsNull || !faultNull {
		t.Fatalf("clean row stored non-NULL rationale columns (reasonsNull=%v faultNull=%v); "+
			"a literal \"null\" is a value every reader then has to special-case", reasonsNull, faultNull)
	}
}

// A rescore rewrites the rationale along with the score.
//
// Rescoring recomputes a grade from stored content plus the tool ledger, so the reasons that
// justified the OLD number are stale the moment the new one is written. Leaving them in place
// would leave the store describing a grade it no longer holds, which is the same silence the
// rationale columns exist to end, reintroduced through the write-back path.
func TestUpdateExerciseResultScore_RewritesTheRationale(t *testing.T) {
	store, err := Open(t.TempDir() + "/rescore.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	row := ExerciseResultRow{
		ID: NewID(), RunID: "r", Model: "m", IntentClass: "TOOL_USE", Complexity: "moderate",
		Prompt: "p", Quality: 0.49,
		GradingReasons: []string{"no tool call recorded (ledger)"},
		LedgerFault:    "tool ledger unreadable; graded on chat text alone",
	}
	if err := InsertExerciseResult(ctx, store, row); err != nil {
		t.Fatalf("insert: %v", err)
	}

	// The ledger now reads, so the row scores full marks with nothing to explain.
	if err := UpdateExerciseResultScore(ctx, store, row.ID, 1.0, true, "clean_pass", nil, ""); err != nil {
		t.Fatalf("rescore: %v", err)
	}

	var q float64
	var reasons, fault string
	if err := store.QueryRowContext(ctx,
		`SELECT quality, COALESCE(grading_reasons_json,''), COALESCE(ledger_fault,'')
		 FROM exercise_results WHERE id = ?`, row.ID).Scan(&q, &reasons, &fault); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if q != 1.0 {
		t.Fatalf("quality = %v, want the rescored value", q)
	}
	if reasons != "" {
		t.Fatalf("stale reasons %q survived a rescore to 1.00; the store now explains a "+
			"deduction the score no longer has", reasons)
	}
	if fault != "" {
		t.Fatalf("stale ledger fault %q survived a rescore that read the ledger cleanly; the "+
			"row still warns its grade is unsupported when it no longer is", fault)
	}
}
