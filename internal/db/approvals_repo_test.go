package db

import (
	"context"
	"testing"
)

func TestApprovalsRepository_CreateAndList(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	row := ApprovalRow{
		ID:        "apr-1",
		ToolName:  "bash",
		ToolInput: `{"cmd":"rm -rf /"}`,
		SessionID: "sess-1",
		TimeoutAt: "2099-01-01 00:00:00",
	}
	if err := repo.Create(ctx, row); err != nil {
		t.Fatalf("Create: %v", err)
	}

	pending, err := repo.ListPending(ctx)
	if err != nil {
		t.Fatalf("ListPending: %v", err)
	}
	if len(pending) != 1 {
		t.Errorf("got %d pending, want 1", len(pending))
	}
	if pending[0].ToolName != "bash" {
		t.Errorf("ToolName = %q, want bash", pending[0].ToolName)
	}
}

func TestApprovalsRepository_ApproveAndDeny(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	if err := repo.Create(ctx, ApprovalRow{
		ID: "apr-1", ToolName: "web_search", ToolInput: `{}`,
		SessionID: "sess-1", TimeoutAt: "2099-01-01 00:00:00",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.Create(ctx, ApprovalRow{
		ID: "apr-2", ToolName: "file_write", ToolInput: `{}`,
		SessionID: "sess-1", TimeoutAt: "2099-01-01 00:00:00",
	}); err != nil {
		t.Fatalf("Create second: %v", err)
	}

	if err := repo.Approve(ctx, "apr-1", "alice"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if err := repo.Deny(ctx, "apr-2", "bob"); err != nil {
		t.Fatalf("Deny: %v", err)
	}

	// No more pending.
	pending, _ := repo.ListPending(ctx)
	if len(pending) != 0 {
		t.Errorf("expected 0 pending after decisions, got %d", len(pending))
	}

	approved, err := repo.Get(ctx, "apr-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if approved.Status != "approved" {
		t.Errorf("Status = %q, want approved", approved.Status)
	}
	if approved.DecidedBy != "alice" {
		t.Errorf("DecidedBy = %q, want alice", approved.DecidedBy)
	}
}

func TestApprovalsRepository_Get_NotFound(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	got, err := repo.Get(ctx, "nonexistent")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Error("expected nil for missing approval")
	}
}

// TestApprovalsRepository_Decide proves the single terminal-decision writer stamps any
// status (the approval manager mirrors approved/denied/timed_out through it).
func TestApprovalsRepository_Decide(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	if err := repo.Create(ctx, ApprovalRow{
		ID: "apr-1", ToolName: "bash", ToolInput: `{}`, SessionID: "s1", TimeoutAt: "2099-01-01 00:00:00",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := repo.Decide(ctx, "apr-1", "timed_out", "system"); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	got, err := repo.Get(ctx, "apr-1")
	if err != nil || got == nil {
		t.Fatalf("Get: %+v %v", got, err)
	}
	if got.Status != "timed_out" || got.DecidedBy != "system" {
		t.Fatalf("got %+v, want timed_out by system", got)
	}
}

// TestApprovalsRepository_ExpirePending proves startup reconciliation marks exactly the
// still-pending rows timed_out, so a restart never leaves false "waiting" rows (the
// synchronous model cannot resume a pending turn across a restart).
func TestApprovalsRepository_ExpirePending(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	for _, id := range []string{"p1", "p2"} {
		if err := repo.Create(ctx, ApprovalRow{
			ID: id, ToolName: "bash", ToolInput: `{}`, SessionID: "s1", TimeoutAt: "2099-01-01 00:00:00",
		}); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}
	if err := repo.Approve(ctx, "p1", "op"); err != nil { // p1 already decided; must be untouched
		t.Fatalf("Approve: %v", err)
	}

	n, err := repo.ExpirePending(ctx)
	if err != nil {
		t.Fatalf("ExpirePending: %v", err)
	}
	if n != 1 {
		t.Fatalf("expired %d, want 1 (only p2 pending)", n)
	}
	p1, _ := repo.Get(ctx, "p1")
	if p1.Status != "approved" {
		t.Fatalf("p1 status = %q, want approved (decided rows untouched)", p1.Status)
	}
	p2, _ := repo.Get(ctx, "p2")
	if p2.Status != "timed_out" {
		t.Fatalf("p2 status = %q, want timed_out", p2.Status)
	}
}
