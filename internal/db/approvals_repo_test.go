package db

import (
	"context"
	"testing"

	"kopos/internal/core"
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

// TestApprovalsRepository_DeniedResumeQueue covers the C3 denial-delivery path: denied and timed_out
// requests (not approved) surface for resume, and the claim is one-shot + denied-only.
func TestApprovalsRepository_DeniedResumeQueue(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	for _, tc := range []struct{ id, status string }{
		{"d1", "denied"}, {"t1", "timed_out"}, {"a1", "approved"},
	} {
		if err := repo.Create(ctx, ApprovalRow{ID: tc.id, ToolName: "browser_type", ToolInput: "{}", SessionID: "s", TimeoutAt: "2099-01-01 00:00:00"}); err != nil {
			t.Fatalf("Create %s: %v", tc.id, err)
		}
		if err := repo.Decide(ctx, tc.id, tc.status, "op"); err != nil {
			t.Fatalf("Decide %s: %v", tc.id, err)
		}
	}

	rows, err := repo.ListDeniedUnresumed(ctx)
	if err != nil {
		t.Fatalf("ListDeniedUnresumed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("ListDeniedUnresumed = %d rows, want 2 (denied + timed_out, NOT approved)", len(rows))
	}

	// Claim is one-shot and denied-only.
	if won, err := repo.ClaimDeniedForResume(ctx, "d1"); err != nil || !won {
		t.Fatalf("first denied claim must win: won=%v err=%v", won, err)
	}
	if won, err := repo.ClaimDeniedForResume(ctx, "d1"); err != nil || won {
		t.Fatalf("second denied claim must lose (already resumed): won=%v err=%v", won, err)
	}
	if wonA, _ := repo.ClaimDeniedForResume(ctx, "a1"); wonA {
		t.Fatal("an approved row must NOT be claimable via the denied claim")
	}

	// After claiming d1, only the still-unresumed timed_out row remains.
	rows, _ = repo.ListDeniedUnresumed(ctx)
	if len(rows) != 1 || rows[0].ID != "t1" {
		t.Fatalf("after claim, remaining denied-unresumed = %+v, want [t1]", rows)
	}
}

// TestApprovalsRepository_StrandedResumeDeadLetter covers the C2 lifecycle: a claimed resume that
// fails is dead-lettered (visible, out of the normal queue) and recoverable via an operator reopen.
func TestApprovalsRepository_StrandedResumeDeadLetter(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	if err := repo.Create(ctx, ApprovalRow{ID: "x1", ToolName: "browser_click", ToolInput: "{}", SessionID: "s", TimeoutAt: "2099-01-01 00:00:00"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Decide(ctx, "x1", "approved", "op"); err != nil {
		t.Fatal(err)
	}
	if won, err := repo.ClaimApprovedForResume(ctx, "x1"); err != nil || !won {
		t.Fatalf("claim: won=%v err=%v", won, err)
	}
	if s, _ := repo.ListStrandedResumes(ctx); len(s) != 0 {
		t.Fatalf("not stranded until a resume error is recorded, got %d", len(s))
	}

	// Record the resume failure -> dead-letter.
	if err := repo.RecordResumeError(ctx, "x1", "context canceled"); err != nil {
		t.Fatal(err)
	}
	stranded, err := repo.ListStrandedResumes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(stranded) != 1 || stranded[0].ID != "x1" || stranded[0].ResumeError != "context canceled" {
		t.Fatalf("stranded = %+v, want [x1 with resume_error]", stranded)
	}
	// A stranded (claimed) row is NOT re-swept by the normal approved queue (at-most-once).
	if a, _ := repo.ListApprovedUnresumed(ctx); len(a) != 0 {
		t.Fatalf("stranded row must not be in the approved-unresumed queue, got %d", len(a))
	}

	// Operator reopen -> clears claim + dead-letter, back in the resume queue.
	if reopened, err := repo.ReopenForResume(ctx, "x1"); err != nil || !reopened {
		t.Fatalf("reopen: reopened=%v err=%v", reopened, err)
	}
	if s, _ := repo.ListStrandedResumes(ctx); len(s) != 0 {
		t.Fatalf("after reopen, nothing stranded, got %d", len(s))
	}
	if a, _ := repo.ListApprovedUnresumed(ctx); len(a) != 1 || a[0].ID != "x1" {
		t.Fatalf("after reopen, x1 must return to the approved-unresumed queue, got %+v", a)
	}
	// Reopening a non-stranded row is a no-op.
	if reopened, _ := repo.ReopenForResume(ctx, "x1"); reopened {
		t.Fatal("reopening a non-stranded row must be a no-op")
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

// TestApprovalsRepository_ExpireOverduePending proves the sweep expires an OVERDUE pending row and
// nothing else. The timeout_at predicate is the load-bearing part: under yield-resume a pending row
// is a suspended turn still waiting for its operator, so expiring one that is not yet overdue would
// kill live work. The RFC3339 timeout_at is also the format the manager writes, so this pins the
// datetime() parse too: a string compare against datetime('now') would not match.
func TestApprovalsRepository_ExpireOverduePending(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	create := func(id, timeoutAt string) {
		if err := repo.Create(ctx, ApprovalRow{
			ID: id, ToolName: "bash", ToolInput: `{}`, SessionID: "s1", TimeoutAt: timeoutAt,
		}); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}
	create("decided", "2000-01-01T00:00:00Z") // overdue, but already decided below
	create("overdue", "2000-01-01T00:00:00Z")
	create("waiting", "2099-01-01T00:00:00Z") // a live suspended turn
	if err := repo.Approve(ctx, "decided", "op"); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	n, err := repo.ExpireOverduePending(ctx)
	if err != nil {
		t.Fatalf("ExpireOverduePending: %v", err)
	}
	if n != 1 {
		t.Fatalf("expired %d rows, want 1 (only the overdue pending)", n)
	}
	for id, want := range map[string]string{"decided": "approved", "overdue": "timed_out", "waiting": "pending"} {
		got, _ := repo.Get(ctx, id)
		if got.Status != want {
			t.Fatalf("%s status = %q, want %q", id, got.Status, want)
		}
	}
}

func TestApprovalsRepository_ClaimApprovedForResume(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	// A pending (undecided) request must NOT be claimable.
	if err := repo.Create(ctx, ApprovalRow{ID: "pend", ToolName: "bash", ToolInput: "{}", SessionID: "s", TimeoutAt: "2099-01-01 00:00:00"}); err != nil {
		t.Fatalf("Create pending: %v", err)
	}
	if won, err := repo.ClaimApprovedForResume(ctx, "pend"); err != nil || won {
		t.Fatalf("claim of pending: won=%v err=%v, want won=false", won, err)
	}

	// An approved request is claimable exactly once (the single-resume idempotency guard).
	if err := repo.Create(ctx, ApprovalRow{ID: "appr", ToolName: "browser_evaluate", ToolInput: `{"script":"x"}`, SessionID: "s2", TimeoutAt: "2099-01-01 00:00:00"}); err != nil {
		t.Fatalf("Create approved: %v", err)
	}
	if err := repo.Approve(ctx, "appr", "operator"); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	// Before claim, it is in the reconciler's work queue.
	q, err := repo.ListApprovedUnresumed(ctx)
	if err != nil || len(q) != 1 || q[0].ID != "appr" {
		t.Fatalf("ListApprovedUnresumed before claim: %v (err %v), want [appr]", q, err)
	}

	won1, err := repo.ClaimApprovedForResume(ctx, "appr")
	if err != nil || !won1 {
		t.Fatalf("first claim: won=%v err=%v, want won=true", won1, err)
	}
	won2, err := repo.ClaimApprovedForResume(ctx, "appr")
	if err != nil || won2 {
		t.Fatalf("second claim must lose (already resumed): won=%v err=%v, want won=false", won2, err)
	}

	// After claim, it leaves the work queue and stays claimed: the claim is one-shot (never
	// released), so an approved side-effecting tool is resumed at most once even if the turn errors.
	if q, err := repo.ListApprovedUnresumed(ctx); err != nil || len(q) != 0 {
		t.Fatalf("ListApprovedUnresumed after claim: %v (err %v), want empty", q, err)
	}
}

// A turn-ceiling continuation rides the approval queue for its DECISION, but it is not a gated tool
// call and must never reach the resume reconciler. Resuming one would synthesize a tool call naming
// core.TurnContinuationApprovalTool -- a tool that does not exist -- against a session rebuilt
// without its tool observations, i.e. it would restart the very workflow the continuation existed to
// preserve. The loop that opened it is still running and consumes the decision in process.
func TestApprovalsRepository_ContinuationRowsNeverEnterTheResumeQueues(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	rows := []ApprovalRow{
		{ID: "cont-ok", ToolName: core.TurnContinuationApprovalTool, SessionID: "s1", TimeoutAt: "2099-01-01 00:00:00"},
		{ID: "cont-no", ToolName: core.TurnContinuationApprovalTool, SessionID: "s2", TimeoutAt: "2099-01-01 00:00:00"},
		{ID: "gated-ok", ToolName: "bash", SessionID: "s3", TimeoutAt: "2099-01-01 00:00:00"},
		{ID: "gated-no", ToolName: "bash", SessionID: "s4", TimeoutAt: "2099-01-01 00:00:00"},
	}
	for _, r := range rows {
		if err := repo.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"cont-ok", "gated-ok"} {
		if err := repo.Decide(ctx, id, "approved", "operator"); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"cont-no", "gated-no"} {
		if err := repo.Decide(ctx, id, "denied", "operator"); err != nil {
			t.Fatal(err)
		}
	}

	approved, err := repo.ListApprovedUnresumed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(approved) != 1 || approved[0].ID != "gated-ok" {
		t.Errorf("approved resume queue = %+v, want only the gated tool call", approved)
	}
	denied, err := repo.ListDeniedUnresumed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(denied) != 1 || denied[0].ID != "gated-no" {
		t.Errorf("denied resume queue = %+v, want only the gated tool call", denied)
	}
}

// TestApprovalsRepository_MatchedRuleRoundTrips proves the operator-facing queries carry the name
// of the [[approvals.rules]] entry that caused the ask (KOP-373, migration 104).
//
// The row IS the approval queue. With several rules on one tool, an operator who cannot see which
// rule stopped a call cannot tell a rule that works from one that is too wide.
//
// A row written by the gated_tools name list has no rule to name and must read empty, which is
// also how every row from before the column reads.
func TestApprovalsRepository_MatchedRuleRoundTrips(t *testing.T) {
	store := testTempStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	byRule := ApprovalRow{
		ID: "apr-rule", ToolName: "send_email", ToolInput: `{"to":"zack@example.com"}`,
		SessionID: "sess-1", TimeoutAt: "2099-01-01 00:00:00", MatchedRule: "external recipient",
	}
	byList := ApprovalRow{
		ID: "apr-list", ToolName: "bash", ToolInput: `{"command":"ls"}`,
		SessionID: "sess-1", TimeoutAt: "2099-01-01 00:00:00",
	}
	for _, row := range []ApprovalRow{byRule, byList} {
		if err := repo.Create(ctx, row); err != nil {
			t.Fatalf("Create(%s): %v", row.ID, err)
		}
	}

	got, err := repo.Get(ctx, "apr-rule")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.MatchedRule != "external recipient" {
		t.Errorf("Get MatchedRule = %q, want %q", got.MatchedRule, "external recipient")
	}
	gotList, err := repo.Get(ctx, "apr-list")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if gotList.MatchedRule != "" {
		t.Errorf("gated_tools row MatchedRule = %q, want empty", gotList.MatchedRule)
	}

	pending, err := repo.ListPending(ctx)
	if err != nil {
		t.Fatalf("ListPending: %v", err)
	}
	seen := map[string]string{}
	for _, p := range pending {
		seen[p.ID] = p.MatchedRule
	}
	if seen["apr-rule"] != "external recipient" {
		t.Errorf("ListPending MatchedRule = %q, want %q", seen["apr-rule"], "external recipient")
	}
	if seen["apr-list"] != "" {
		t.Errorf("ListPending gated_tools row MatchedRule = %q, want empty", seen["apr-list"])
	}
}
