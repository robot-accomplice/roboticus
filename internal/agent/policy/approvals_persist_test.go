package policy

import (
	"context"
	"sync"
	"testing"
	"time"
)

type fakePersister struct {
	mu      sync.Mutex
	created []string
	rules   map[string]string // id -> matched rule name written to the row
	decided map[string]string // id -> status
}

func (f *fakePersister) Create(id, _, _, _, _, _, _, matchedRule string) {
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

	// Timeout (via Wait self-expiry).
	req := m.RequestApproval("a3", "bash", "{}", "s1", "t1", Requester{})
	m.mu.Lock()
	req.TimeoutAt = time.Now().Add(-time.Second)
	m.mu.Unlock()
	m.Wait(context.Background(), "a3")
	if got := fp.statusOf("a3"); got != string(ApprovalTimedOut) {
		t.Fatalf("timeout mirrored as %q, want timed_out", got)
	}
}
