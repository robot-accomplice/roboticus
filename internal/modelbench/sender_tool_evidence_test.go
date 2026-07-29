package modelbench

// Code organization: test file split by responsibility (~500-line cap).

import (
	"context"
	"testing"

	"roboticus/internal/db"
)

// The tool ledger must be readable against the REAL migrated schema.
//
// The defect this encodes: ListToolCallsByTurn selected `arguments_json` from a
// table whose column is `input`. Every call errored, TurnToolEvidenceFromStore
// swallowed the error and returned its zero value, and the three grading
// mechanisms that read it (tool grounding #5, written-artifact recovery #3,
// answer grounding #14) reported "the model called no tools" for every turn on
// every model. TOOL_USE was graded on chat phrasing alone, so a model whose
// wording missed the phrase list failed with a full ledger behind it. Nothing
// surfaced, because absent evidence and broken evidence looked identical.
//
// This test opens a real store so the migrations define the columns. A fake row
// source or a hand-built table would have passed while production errored, which
// is the whole reason the defect survived: the query was never run against the
// schema it queries.
func TestTurnToolEvidenceFromStore_ReadsTheRealSchema(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/evidence.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	const sid, tid = "sess-evidence", "turn-evidence"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'benchmark', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, tid, sid); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	for _, tc := range []struct{ id, name, input, output, status string }{
		{"tc-1", "query_table", `{"table":"sessions"}`, "310 rows", "success"},
		{"tc-2", "write_file", `{"path":"/tmp/solve.go","content":"package main"}`, "written", "success"},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, 5, datetime('now'))`,
			tc.id, tid, tc.name, tc.input, tc.output, tc.status); err != nil {
			t.Fatalf("seed tool call %s: %v", tc.id, err)
		}
	}

	ev := TurnToolEvidenceFromStore(ctx, store, tid)

	if !ev.ToolAttempted {
		t.Error("ToolAttempted is false with two ledger rows for the turn; a grader reading " +
			"this cannot tell a model that never called a tool from a ledger it failed to read")
	}
	if !ev.ToolSucceeded {
		t.Error("ToolSucceeded is false though a value-bearing tool returned output; TOOL_USE " +
			"then falls through to chat-phrase matching, which is the grading defect")
	}
	if ev.ToolOutput == "" {
		t.Error("ToolOutput is empty, so the #14 answer-grounding check has nothing to compare against")
	}
	if ev.WrittenArtifact == "" {
		t.Error("WrittenArtifact is empty though a file-write tool carried content; the CODING " +
			"grader then scores a file-delivered solution as 'no artifact found'")
	}
}
