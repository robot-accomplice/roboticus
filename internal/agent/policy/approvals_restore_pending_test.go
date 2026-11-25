package policy

import (
	"testing"
	"time"
)

// RestorePending closes the DECISION half of the restart gap.
//
// WHY IT MATTERS: Approve and Deny read m.requests, which lives in memory only. After a restart
// that map is empty, so a request still pending in the database answers "not found" to every
// decision. The operator's answer is refused and the request can only time out. The reconciler
// restored DECIDED rows only, so the resume half worked and the decision half did not.
func TestRestorePending_MakesAColdRowDecidable(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true})
	timeoutAt := time.Now().Add(10 * time.Minute)

	m.RestorePending("ap-1", "send_email", `{"to":"a@b.c"}`, "sess-1",
		Requester{SenderID: "123", Platform: "telegram"}, timeoutAt)

	if got := m.Status("ap-1"); got != ApprovalPending {
		t.Fatalf("status = %q, want pending", got)
	}
	// THE done CHANNEL MUST BE OPEN. RestoreDecided creates an entry with an already-closed
	// channel; reusing it for a pending row would panic here, because Approve closes it.
	if err := m.Approve("ap-1", "operator_chat:telegram:123"); err != nil {
		t.Fatalf("Approve after RestorePending: %v", err)
	}
	if got := m.Status("ap-1"); got != ApprovalApproved {
		t.Fatalf("status = %q, want approved", got)
	}
}

// A LIVE entry always wins. The warm request holds the done channel the suspended turn waits on,
// so overwriting it with a fresh one would strand that turn for ever.
func TestRestorePending_NeverOverwritesAWarmRequest(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true})
	live := m.RequestApproval("ap-live", "send_email", `{"to":"live"}`, "sess-1", "turn-1",
		Requester{SenderID: "123", Platform: "telegram"})

	m.RestorePending(live.ID, "send_email", `{"to":"stale"}`, "sess-1",
		Requester{SenderID: "123", Platform: "telegram"}, time.Now().Add(time.Minute))

	if got := m.Get(live.ID); got == nil || got.ToolInput != `{"to":"live"}` {
		t.Fatalf("the warm request was overwritten: %+v", got)
	}
}
