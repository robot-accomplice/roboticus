// Code organization: test file split from turn_finalize_test.go by responsibility (~500-line cap).
// This half covers the turn's forensic interruption record: the tool-ledger counts, the named
// un-doable side effects, and quiesce verified rather than assumed. The other halves cover task
// terminal state (turn_finalize_test.go) and subprocess reaping (turn_reap_test.go).
package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/db"
)

// An interruption record must be WHOLE: the columns Part 1 left defaulted are populated here from
// the tool-work ledger. tools_completed counts the tools that finished, tools_in_flight the ones
// whose effect was unsettled when the turn was taken away, and side_effects_committed NAMES the
// un-doable actions a cancel cannot reverse (a bash run, a file written). A read tool commits nothing
// and must never appear there; a failed side-effecting tool did not commit and must not either.
func TestFinalizeTurn_InterruptionRecordCountsTheToolLedger(t *testing.T) {
	p, pc := newFinalizeFixture(t)
	seedTurnRow(t, p, pc)
	// bash ran (execution, un-doable) and a file read completed (no side effect); a file write was
	// delivered but unconfirmed when the turn stopped (in flight, and its effect may have landed).
	seedToolCall(t, p, pc.turnID, "bash", "success")
	seedToolCall(t, p, pc.turnID, "read_file", "success")
	seedToolCall(t, p, pc.turnID, "write_file", "unconfirmed")
	// A side-effecting tool that reported failure committed nothing and must not be named.
	seedToolCall(t, p, pc.turnID, "write_file", "failed")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.finalizeTurn(ctx, pc, ctx.Err())

	var completed, inFlight int
	var sideEffects string
	if err := p.store.QueryRowContext(context.Background(),
		`SELECT tools_completed, tools_in_flight, side_effects_committed FROM turn_interruptions WHERE turn_id = ?`,
		pc.turnID,
	).Scan(&completed, &inFlight, &sideEffects); err != nil {
		t.Fatalf("read interruption record: %v", err)
	}
	// success rows (bash, read_file) plus the reported-failure write are FINISHED; only the unconfirmed
	// write was still in flight.
	if completed != 3 {
		t.Errorf("tools_completed = %d, want 3: two successes plus the reported failure all finished", completed)
	}
	if inFlight != 1 {
		t.Errorf("tools_in_flight = %d, want 1: the unconfirmed write was unsettled at cancel", inFlight)
	}
	if sideEffects != "bash, write_file" {
		t.Errorf("side_effects_committed = %q, want %q: only committed un-doable actions, named once, sorted; read_file commits nothing and the failed write did not land",
			sideEffects, "bash, write_file")
	}
}

// A cancel that does not QUIESCE within its deadline is not a clean interruption, it is an incident:
// an execution is still unwound behind the turn. The record must say so with quiesced=0 rather than
// inherit the DEFAULT 1 that would claim a settle that never happened.
func TestFinalizeTurn_NonQuiescedCancelIsRecordedAsAnIncident(t *testing.T) {
	restore := shrinkQuiesceTimeout(t)
	defer restore()

	p, pc := newFinalizeFixture(t)
	// An execution that entered the turn's group and never returned: the group cannot quiesce.
	pc.procGroup.EnterInFlight()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.finalizeTurn(ctx, pc, ctx.Err())

	var quiesced int
	if err := p.store.QueryRowContext(context.Background(),
		`SELECT quiesced FROM turn_interruptions WHERE turn_id = ?`, pc.turnID,
	).Scan(&quiesced); err != nil {
		t.Fatalf("read interruption record: %v", err)
	}
	if quiesced != 0 {
		t.Errorf("quiesced = %d, want 0: an execution never returned, so the cancel did not quiesce and the row must record the incident", quiesced)
	}
}

// A store read failure must not silently understate the committed side effects. readToolLedger's
// contract is that what a cancel cannot undo is NAMED, not hidden; on a ListByTurn error the honest
// value is "unknown", not the empty string a turn that verifiably committed nothing gets. If the ledger
// is unreadable at the moment a bash-running turn is cancelled, an operator reading side_effects_committed
// must see it could not be verified, never a value identical to a clean turn.
func TestFinalizeTurn_UnreadableToolLedgerIsNamedNotHidden(t *testing.T) {
	p, pc := newFinalizeFixture(t)
	// Make the tool ledger unreadable: the SELECT in ListByTurn then errors, the transient-contention
	// shape the record must survive without lying. The interruption INSERT does not touch tool_calls, so
	// the row is still written - with the un-verifiability named.
	if _, err := p.store.ExecContext(context.Background(), `DROP TABLE tool_calls`); err != nil {
		t.Fatalf("drop tool_calls: %v", err)
	}

	p.recordInterruption(pc, pc.session.ID, finalizeFixtureStage, context.Canceled, 0, true)

	var sideEffects string
	if err := p.store.QueryRowContext(context.Background(),
		`SELECT side_effects_committed FROM turn_interruptions WHERE turn_id = ?`, pc.turnID,
	).Scan(&sideEffects); err != nil {
		t.Fatalf("read interruption record: %v", err)
	}
	if sideEffects != sideEffectsUnverified {
		t.Errorf("side_effects_committed = %q, want %q: an unreadable ledger must be NAMED as unverified, "+
			"not written as the empty string a turn that verifiably committed nothing gets - a side-effecting "+
			"tool may already have committed", sideEffects, sideEffectsUnverified)
	}
}

// A FAILED reap is never quiesced, even when the tool loop drained. verifyTurnQuiesce ANDs reapOK with
// drained precisely so a surviving subprocess (reapOK=false) is recorded as un-settled whatever the
// executions did. This drives the reapOK=false axis the other quiesce tests never reach - both of them
// leave reapOK true and vary only drained - so it is the test that goes RED if the conjunction is
// weakened to `return drained`, which would record a surviving subprocess as a clean settle.
func TestFinalizeTurn_FailedReapIsNotQuiescedEvenWhenDrained(t *testing.T) {
	p, pc := newFinalizeFixture(t)
	// The group is empty, so WaitQuiesced returns drained=true immediately: the ONLY thing that can make
	// this row quiesced=0 is the failed reap threaded in as reapOK=false. That isolates the axis.
	p.recordInterruption(pc, pc.session.ID, finalizeFixtureStage, context.Canceled, 0, false)

	var reapOK, quiesced int
	if err := p.store.QueryRowContext(context.Background(),
		`SELECT reap_ok, quiesced FROM turn_interruptions WHERE turn_id = ?`, pc.turnID,
	).Scan(&reapOK, &quiesced); err != nil {
		t.Fatalf("read interruption record: %v", err)
	}
	if reapOK != 0 {
		t.Fatalf("reap_ok = %d, want 0: the test drives a failed reap", reapOK)
	}
	if quiesced != 0 {
		t.Errorf("quiesced = %d, want 0: a failed reap leaves a subprocess that may have survived, so the "+
			"turn did not settle even though its tool loop drained; recording quiesced=1 here would claim a "+
			"settle that did not happen", quiesced)
	}
}

// seedTurnRow inserts the turns row the tool_calls foreign key requires before a ledger row can be
// written for the fixture's turn.
func seedTurnRow(t *testing.T, p *Pipeline, pc *pipelineContext) {
	t.Helper()
	if _, err := p.store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id) VALUES (?, ?)`, pc.session.ID, "agent-finalize"); err != nil {
		t.Fatalf("seed session row: %v", err)
	}
	if _, err := p.store.ExecContext(context.Background(),
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`, pc.turnID, pc.session.ID); err != nil {
		t.Fatalf("seed turn row: %v", err)
	}
}

// seedToolCall writes one completed tool-call ledger row for a turn, the durable record finalizeTurn
// reads to reconstruct what the interrupted turn had done.
func seedToolCall(t *testing.T, p *Pipeline, turnID, toolName, status string) {
	t.Helper()
	if err := db.NewToolsRepository(p.store).Record(context.Background(), db.ToolCallRow{
		ID: db.NewID(), TurnID: turnID, ToolName: toolName, Input: "{}", Status: status,
	}); err != nil {
		t.Fatalf("seed tool call: %v", err)
	}
}

// shrinkQuiesceTimeout drops the quiesce verification deadline to zero for the duration of a test, so
// a non-quiescing group is observed as an incident without a real wait. It restores the prior value.
func shrinkQuiesceTimeout(t *testing.T) func() {
	t.Helper()
	prev := quiesceVerifyTimeout
	quiesceVerifyTimeout = 0
	return func() { quiesceVerifyTimeout = prev }
}
