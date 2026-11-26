package policy

import (
	"sync"
	"testing"
	"time"
)

type fakePersister struct {
	mu      sync.Mutex
	created []string
	rules   map[string]string // id -> matched rule name written to the row
	decided map[string]string // id -> status
	claimed map[string]bool   // id -> claimed as consumed in-process
}

func (f *fakePersister) Create(id, _, _, _ string, _ time.Time, _, _, matchedRule string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, id)
	if f.rules == nil {
		f.rules = map[string]string{}
	}
	f.rules[id] = matchedRule
}

func (f *fakePersister) ruleOf(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rules[id]
}

func (f *fakePersister) Decide(id, status, _ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.decided == nil {
		f.decided = map[string]string{}
	}
	f.decided[id] = status
}

func (f *fakePersister) statusOf(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.decided[id]
}

func (f *fakePersister) ClaimConsumed(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimed == nil {
		f.claimed = map[string]bool{}
	}
	f.claimed[id] = true
}

func (f *fakePersister) wasClaimed(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.claimed[id]
}

// TestApprovalManager_MirrorsLifecycleToPersister proves the manager mirrors every
// lifecycle transition to the durable store: a request is created, and approve / deny /
// timeout each record their terminal status. Persistence is the audit + cross-restart
// half of the persisted PendingAction queue.
func TestApprovalManager_MirrorsLifecycleToPersister(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, TimeoutSeconds: 60})
	fp := &fakePersister{}
	m.SetPersister(fp)

	// Create.
	m.RequestApproval("a1", "bash", "{}", "s1", "t1", Requester{})
	if len(fp.created) != 1 || fp.created[0] != "a1" {
		t.Fatalf("create not mirrored: %+v", fp.created)
	}

	// Approve.
	if err := m.Approve("a1", "op"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if got := fp.statusOf("a1"); got != string(ApprovalApproved) {
		t.Fatalf("approve mirrored as %q, want approved", got)
	}

	// Deny.
	m.RequestApproval("a2", "bash", "{}", "s1", "t1", Requester{})
	if err := m.Deny("a2", "op", "no"); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	if got := fp.statusOf("a2"); got != string(ApprovalDenied) {
		t.Fatalf("deny mirrored as %q, want denied", got)
	}

	// Timeout. The sweep is the ONLY thing that expires a pending approval now: the blocking
	// Wait that used to self-expire on the gate path is deleted, so an unanswered request that is
	// never swept stays pending forever and its suspended turn never resumes.
	req := m.RequestApproval("a3", "bash", "{}", "s1", "t1", Requester{})
	m.mu.Lock()
	req.TimeoutAt = time.Now().Add(-time.Second)
	m.mu.Unlock()
	m.ExpireTimedOut()
	if got := fp.statusOf("a3"); got != string(ApprovalTimedOut) {
		t.Fatalf("timeout mirrored as %q, want timed_out", got)
	}
}
