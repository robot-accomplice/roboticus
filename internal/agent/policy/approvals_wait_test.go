package policy

import (
	"context"
	"testing"
	"time"
)

// TestApprovalManager_Wait_Approve proves a blocked turn resumes with Approved the
// instant an operator approves on the shared manager (the /api/approvals/{id}/approve
// route calls Approve). The goroutine + channel synchronize deterministically — no sleep.
func TestApprovalManager_Wait_Approve(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, TimeoutSeconds: 60})
	m.RequestApproval("a1", "bash", "{}", "s1", "t1", Requester{})
	go func() { _ = m.Approve("a1", "operator") }()
	if st := m.Wait(context.Background(), "a1"); st != ApprovalApproved {
		t.Fatalf("Wait = %s, want approved", st)
	}
}

// TestApprovalManager_Wait_Deny proves denial resolves the wait to Denied (tool must
// not run).
func TestApprovalManager_Wait_Deny(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, TimeoutSeconds: 60})
	m.RequestApproval("a1", "bash", "{}", "s1", "t1", Requester{})
	go func() { _ = m.Deny("a1", "operator", "too risky") }()
	if st := m.Wait(context.Background(), "a1"); st != ApprovalDenied {
		t.Fatalf("Wait = %s, want denied", st)
	}
}

// TestApprovalManager_Wait_Timeout proves a request past its deadline self-expires
// rather than blocking the turn forever, even with no external sweeper running.
func TestApprovalManager_Wait_Timeout(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, TimeoutSeconds: 60})
	req := m.RequestApproval("a1", "bash", "{}", "s1", "t1", Requester{})
	m.mu.Lock()
	req.TimeoutAt = time.Now().Add(-time.Second) // already past
	m.mu.Unlock()
	if st := m.Wait(context.Background(), "a1"); st != ApprovalTimedOut {
		t.Fatalf("Wait = %s, want timed_out", st)
	}
}

// TestApprovalManager_Wait_CtxCancelFailsClosed proves a cancelled turn (deadline or
// shutdown) never resolves to Approved — the gated tool must not run.
func TestApprovalManager_Wait_CtxCancelFailsClosed(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, TimeoutSeconds: 60})
	m.RequestApproval("a1", "bash", "{}", "s1", "t1", Requester{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if st := m.Wait(ctx, "a1"); st == ApprovalApproved {
		t.Fatalf("Wait on cancelled ctx must not approve, got %s", st)
	}
}

// TestApprovalManager_Wait_UnknownFailsClosed proves an unknown request id fails
// closed (never approves a call the manager has no record of).
func TestApprovalManager_Wait_UnknownFailsClosed(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, TimeoutSeconds: 60})
	if st := m.Wait(context.Background(), "nope"); st != ApprovalDenied {
		t.Fatalf("unknown request Wait = %s, want denied", st)
	}
}

// TestApprovalManager_EnabledReflectsConfig proves gating enforcement is opt-in via
// approvals.enabled, so a gated_tools list alone does not change execution semantics.
func TestApprovalManager_EnabledReflectsConfig(t *testing.T) {
	if !NewApprovalManager(ApprovalsConfig{Enabled: true}).Enabled() {
		t.Fatal("Enabled() should be true when configured")
	}
	if NewApprovalManager(ApprovalsConfig{}).Enabled() {
		t.Fatal("Enabled() should be false by default")
	}
}
