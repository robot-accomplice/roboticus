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
	for _, tc := range []struct {
		id, name, input, status string
		output                  any
	}{
		{"tc-1", "query_table", `{"table":"sessions"}`, "success", "310 rows"},
		{"tc-2", "write_file", `{"path":"/tmp/solve.go","content":"package main"}`, "success", "written"},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, NULL, datetime('now'))`,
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

// A tool call that returned NOTHING is still a tool call.
//
// output and duration_ms are nullable, and a tool that produced no output writes NULL to both.
// Scanning NULL into string/int64 fails the ENTIRE row, so the call vanished from the evidence:
// six of them in one real turn, every one graded as though the model had called nothing. It
// cannot ground an answer, since nothing came back to ground it in, but it is unambiguously an
// ATTEMPT, and separating "tried and got nothing" from "never tried" is the only thing
// ToolAttempted exists for.
//
// The NULL row is the ONLY row here on purpose. Beside a normal one it proves nothing, because
// the normal one satisfies every assertion on its own.
func TestTurnToolEvidenceFromStore_CountsACallThatReturnedNothing(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/nullout.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	const sid, tid = "sess-null", "turn-null"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'benchmark', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, tid, sid); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms, created_at)
		 VALUES ('tc-null', ?, 'bash', '{"cmd":"true"}', NULL, 'success', NULL, datetime('now'))`,
		tid); err != nil {
		t.Fatalf("seed tool call: %v", err)
	}

	ev := TurnToolEvidenceFromStore(ctx, store, tid)

	if !ev.ToolAttempted {
		t.Fatal("a recorded call with a NULL output was not counted as attempted; the row failed " +
			"to scan and the model reads as having called nothing")
	}
	if ev.ToolSucceeded {
		t.Error("a call that returned no output cannot ground an answer, so it must not be " +
			"credited as a value-bearing success")
	}
}

// A tool call the ledger recorded as FAILED must reach the benchmark.
//
// The defect this encodes: TurnToolEvidenceFromStore read status, output and duration_ms for
// every row, then kept output only from status=success rows and never read duration_ms at all.
// So a write_file the sandbox refused left NO trace in the evidence -- the refusal text was
// dropped, its suspiciously-fast duration was dropped, and the row reached the grader looking
// exactly like a turn where the model simply chose not to write anything.
//
// That is how a Qwen2.5-Coder-7B CODING baseline collapsed from 0.76 to 0.21 on 2026-08-04 and
// was recorded as the MODEL's quality: the framework refused the write, the model narrated the
// refusal, and nothing in the row said the framework had been the cause. The benchmark could not
// act on evidence it was never handed, so carrying it is the precondition for detecting a
// framework fault at all -- not a nicety on top of a detector.
//
// The collector stays dumb on purpose: it reports what the ledger said, and does NOT decide
// which faults are policy denials or which durations are too fast. Classification belongs to the
// detector, so the two can be tested apart and the collector cannot quietly filter away the
// evidence a future signal needs.
func TestTurnToolEvidenceFromStore_CarriesFailedToolCalls(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/faults.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	const sid, tid = "sess-faults", "turn-faults"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'a', 'benchmark', 'active', datetime('now'), datetime('now'))`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, tid, sid); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	// A refused write beside a clean read: the successful row must not mask the failed one.
	for _, tc := range []struct {
		id, name, input, status, output string
		durationMs                      int64
	}{
		{"tf-1", "read_file", `{"path":"/tmp/spec.md"}`, "success", "spec contents", 12},
		{"tf-2", "write_file", `{"path":"Desktop/RLDecode.go"}`, "error",
			"absolute paths must be in allowed_paths list", 0},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, datetime('now'))`,
			tc.id, tid, tc.name, tc.input, tc.output, tc.status, tc.durationMs); err != nil {
			t.Fatalf("seed tool call %s: %v", tc.id, err)
		}
	}

	ev := TurnToolEvidenceFromStore(ctx, store, tid)

	if len(ev.Faults) != 1 {
		t.Fatalf("Faults = %d, want 1: the refused write is the only non-success row, and without "+
			"it the benchmark cannot tell a framework refusal from a model that wrote nothing", len(ev.Faults))
	}
	f := ev.Faults[0]
	if f.ToolName != "write_file" {
		t.Errorf("ToolName = %q, want write_file", f.ToolName)
	}
	if f.Status != "error" {
		t.Errorf("Status = %q, want the ledger's own status verbatim", f.Status)
	}
	if f.Output != "absolute paths must be in allowed_paths list" {
		t.Errorf("Output = %q: the refusal REASON is the evidence; dropping it leaves only the "+
			"model's narration of the refusal, which is not a record of anything", f.Output)
	}
	if f.DurationMs != 0 {
		t.Errorf("DurationMs = %d, want 0: a write refused in under a millisecond never touched "+
			"the filesystem, and that timing is one of the fault signals", f.DurationMs)
	}
	// The successful row must still be reported as before.
	if !ev.ToolSucceeded || ev.ToolOutput != "spec contents" {
		t.Errorf("the successful call was disturbed: ToolSucceeded=%v ToolOutput=%q",
			ev.ToolSucceeded, ev.ToolOutput)
	}
}
