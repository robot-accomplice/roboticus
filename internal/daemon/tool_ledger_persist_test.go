package daemon

import (
	"context"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/db"
)

// A barge-in cancels the turn's context tree. The tool-ledger WRITE must survive that cancellation:
// a tool that has JUST committed a side effect (an email send, a bash run, a file write) must leave a
// tool_calls row, or the turn_interruptions record reads an empty ledger and under-claims a committed,
// un-doable side effect as a clean turn. So the record-write context is deliberately detached from the
// turn's cancellable context. This test cancels the passed context and proves the row still persists;
// the mutation that reddens it is routing the write back through the turn's cancellable context.
func TestRecordToolExecution_SurvivesTurnCancellation(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/ledger.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	seedTurn(t, store, ctx, "sess-1", "turn-1")

	adapter := &toolCallRecorderAdapter{store: store}

	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel() // the barge-in already fired: the turn's context tree is cancelled

	if err := adapter.RecordToolExecution(cancelledCtx, agent.ToolExecutionRecord{
		TurnID:     "turn-1",
		ToolCallID: "call-1",
		ToolName:   "send_email",
		Status:     "success",
	}); err != nil {
		t.Fatalf("the ledger write must survive turn cancellation, got: %v", err)
	}

	rows, err := db.NewToolsRepository(store).ListByTurn(ctx, "turn-1")
	if err != nil {
		t.Fatalf("ListByTurn: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("a committed tool must leave a ledger row despite the barge-in; got %d rows", len(rows))
	}
	if rows[0].ToolName != "send_email" {
		t.Errorf("ledger row = %q, want send_email", rows[0].ToolName)
	}
}
