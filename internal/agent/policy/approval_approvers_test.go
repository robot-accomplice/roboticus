package policy

import (
	"errors"
	"sync"
	"testing"
)

// refusalPersister is a fakePersister that also records refused decisions, as the daemon's adapter does.
type refusalPersister struct {
	fakePersister
	rmu     sync.Mutex
	refused []string // "id/attempted/operator"
}

func (r *refusalPersister) RefuseDecision(id, attempted, operator string) {
	r.rmu.Lock()
	defer r.rmu.Unlock()
	r.refused = append(r.refused, id+"/"+attempted+"/"+operator)
}

func pendingWithApprovers(t *testing.T, approvers ...string) (*ApprovalManager, *refusalPersister) {
	t.Helper()
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, GatedTools: []string{"send_email"}, Approvers: approvers})
	p := &refusalPersister{}
	m.SetPersister(p)
	m.RequestApproval("a1", "send_email", `{"to":"x@example.com"}`, "s1", "t1", Requester{})
	return m, p
}

// TestApprovers_OutsideOperatorCannotDecide is the acceptance test for KOP-374.
//
// An approvers list names who may answer. If an operator outside it could still approve, the list
// would be decoration; if they could DENY, anyone could kill an operator's workflow. Either way the
// request must stay pending for a listed operator, and the attempt must leave a record, because a
// refused decision is exactly the event an operator reviewing access needs to see.
func TestApprovers_OutsideOperatorCannotDecide(t *testing.T) {
	cases := []struct {
		name, attempted string
		decide          func(m *ApprovalManager) error
	}{
		{"approve", "approved", func(m *ApprovalManager) error { return m.Approve("a1", "mallory") }},
		{"deny", "denied", func(m *ApprovalManager) error { return m.Deny("a1", "mallory", "no") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, p := pendingWithApprovers(t, "alice", "bob")
			err := tc.decide(m)
			if !errors.Is(err, ErrApproverNotAllowed) {
				t.Fatalf("err = %v, want ErrApproverNotAllowed", err)
			}
			if got := m.Status("a1"); got != ApprovalPending {
				t.Fatalf("status = %s, want pending: an operator outside the list decided the request", got)
			}
			if got := p.statusOf("a1"); got != "" {
				t.Errorf("persisted decision %q, want none", got)
			}
			if want := "a1/" + tc.attempted + "/mallory"; len(p.refused) != 1 || p.refused[0] != want {
				t.Errorf("refusals persisted = %v, want [%s]", p.refused, want)
			}
			refusals := m.GetJSON("a1")["refused_decisions"]
			if refusals == nil {
				t.Errorf("the approval JSON does not show the refused decision")
			}
			// A listed operator can still decide after the refusal.
			if err := m.Approve("a1", "alice"); err != nil {
				t.Fatalf("listed operator refused after an outside attempt: %v", err)
			}
		})
	}
}

// TestApprovers_IdentityMustMatchExactly proves the comparison fails closed. Operator ids are
// identities, not names: "Alice" is not "alice", and an absent operator is nobody, not everybody.
func TestApprovers_IdentityMustMatchExactly(t *testing.T) {
	for _, op := range []string{"", "Alice", " alice", "alice "} {
		m, _ := pendingWithApprovers(t, "alice")
		if err := m.Approve("a1", op); !errors.Is(err, ErrApproverNotAllowed) {
			t.Errorf("operator %q: err = %v, want ErrApproverNotAllowed", op, err)
		}
	}
}

// TestApprovers_ListedOperatorDecides proves the list admits the operators it names.
func TestApprovers_ListedOperatorDecides(t *testing.T) {
	m, p := pendingWithApprovers(t, "alice", "bob")
	if err := m.Deny("a1", "bob", "not today"); err != nil {
		t.Fatalf("listed operator refused: %v", err)
	}
	if got := m.Status("a1"); got != ApprovalDenied {
		t.Fatalf("status = %s, want denied", got)
	}
	if len(p.refused) != 0 {
		t.Errorf("refusals recorded for a listed operator: %v", p.refused)
	}
}

// TestApprovers_EmptyDefaultLetsEveryOperatorDecide proves the default is unchanged behaviour. An
// install with no approvers list must keep working exactly as before KOP-374, or upgrading would
// strand every pending approval.
func TestApprovers_EmptyDefaultLetsEveryOperatorDecide(t *testing.T) {
	for _, op := range []string{"api", "anyone", "Alice"} {
		m, p := pendingWithApprovers(t)
		if err := m.Approve("a1", op); err != nil {
			t.Fatalf("operator %q refused with no approvers list: %v", op, err)
		}
		if len(p.refused) != 0 {
			t.Errorf("refusals recorded with no approvers list: %v", p.refused)
		}
	}
}
