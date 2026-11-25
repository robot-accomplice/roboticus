package policy

import (
	"errors"
	"sync"
	"testing"
)

type fakeNotifier struct {
	mu   sync.Mutex
	sent []ApprovalRequest
}

func (f *fakeNotifier) NotifyPending(req ApprovalRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, req)
}

// CanReachOperator: the fake is always reachable, so a test that is not about
// undeliverability keeps exercising the notify path.
func (f *fakeNotifier) CanReachOperator(Requester) error { return nil }

func (f *fakeNotifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// A pending request waits on a human. If nobody is told, it times out unseen, so
// every request that waits must reach the notifier.
func TestRequestApproval_NotifiesOperator(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true})
	n := &fakeNotifier{}
	m.SetNotifier(n)

	m.RequestApproval("a1", "bash", `{"command":"ls"}`, "s1", "t1", Requester{})

	if n.count() != 1 {
		t.Fatalf("notifications = %d, want 1", n.count())
	}
	if got := n.sent[0]; got.ID != "a1" || got.ToolName != "bash" || got.Status != ApprovalPending {
		t.Fatalf("notified %+v, want the pending a1 bash request", got)
	}
}

// An operator-chat approval is already decided. A message that asks the operator
// to approve it would ask for a decision that was already made.
func TestRecordOperatorApproval_ApprovedWithoutNotice(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true})
	n := &fakeNotifier{}
	fp := &fakePersister{}
	m.SetNotifier(n)
	m.SetPersister(fp)

	if err := m.RecordOperatorApproval("a1", "bash", "{}", "s1", "t1", Requester{}, "operator_chat:telegram:123"); err != nil {
		t.Fatalf("RecordOperatorApproval: %v", err)
	}
	if n.count() != 0 {
		t.Fatalf("notifications = %d, want 0 for a decided request", n.count())
	}
	req := m.Get("a1")
	if req == nil || req.Status != ApprovalApproved || req.Operator != "operator_chat:telegram:123" {
		t.Fatalf("request = %+v, want approved by the chat operator", req)
	}
	if len(fp.created) != 1 || fp.statusOf("a1") != string(ApprovalApproved) {
		t.Fatalf("audit row: created=%v status=%q, want one approved row", fp.created, fp.statusOf("a1"))
	}
}

// An operator-chat approval is acted on INSIDE the asking turn: the gate returns "proceed" and
// the tool runs on that goroutine. The row must therefore be claimed as consumed, because the
// resume reconciler resumes every approved row that carries no claim. Without the claim the
// reconciler re-seeds the approved call and the turn runs it a second time -- a second
// send_email, a second calendar_create_event, a second bash.
func TestRecordOperatorApproval_ClaimsTheRowSoTheReconcilerSkipsIt(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true})
	fp := &fakePersister{}
	m.SetPersister(fp)

	if err := m.RecordOperatorApproval("a1", "send_email", "{}", "s1", "t1", Requester{}, "operator_chat:telegram:123"); err != nil {
		t.Fatalf("RecordOperatorApproval: %v", err)
	}
	if !fp.wasClaimed("a1") {
		t.Fatal("the in-process approval was not claimed; the reconciler would resume it and send the mail twice")
	}
}

// A refused approval creates no row, so it must claim nothing. A claim on an id that was never
// approved would be a write against another request's row.
func TestRecordOperatorApproval_NotApproverClaimsNothing(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, Approvers: []string{"jon"}})
	fp := &fakePersister{}
	m.SetPersister(fp)

	if err := m.RecordOperatorApproval("a1", "send_email", "{}", "s1", "t1", Requester{}, "operator_chat:telegram:123"); !errors.Is(err, ErrApproverNotAllowed) {
		t.Fatalf("err = %v, want ErrApproverNotAllowed", err)
	}
	if fp.wasClaimed("a1") {
		t.Fatal("claimed a row for an approval that was refused")
	}
}

// An identity outside approvals.approvers cannot approve. Nothing was refused by a
// person, so no request and no refused decision may be left behind.
func TestRecordOperatorApproval_NotApproverLeavesNothing(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, Approvers: []string{"jon"}})
	err := m.RecordOperatorApproval("a1", "bash", "{}", "s1", "t1", Requester{}, "operator_chat:telegram:123")
	if !errors.Is(err, ErrApproverNotAllowed) {
		t.Fatalf("err = %v, want ErrApproverNotAllowed", err)
	}
	if m.Get("a1") != nil {
		t.Fatal("a request was created for an identity that cannot approve")
	}
}
