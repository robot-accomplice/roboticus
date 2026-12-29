// Code organization: part of package policy, split from approvals.go by responsibility (telling the
// operator about a request, and recording an approval the operator gave outside the API).
package policy

import "fmt"

// ApprovalNotifier tells the operator that a request waits on them. It receives a copy, so it
// never reads the request while the manager changes it. A failed notice must not fail the request.
type ApprovalNotifier interface {
	NotifyPending(req ApprovalRequest)
	// CanReachOperator reports whether anyone could receive a notice about THIS request. It
	// answers from CONFIGURATION ONLY (is an operator identity set, is an adapter registered
	// for it, is the requester a person in a chat at all) and never sends, because it runs on
	// the gate's own path. A nil error does not promise the send will succeed; a non-nil error
	// names why no one can be told, and the manager refuses the request rather than let it
	// stall until approvals.timeout_seconds.
	//
	// IT TAKES THE REQUESTER because reachability is not a property of the configuration alone.
	// A call from the HTTP API or the control surface has no person in a chat to ask, and the
	// answer for that request is "nobody" however many operators are configured. Asking the
	// global question there produced the 2026-11-23 defect: the gate parked an API call for its
	// full 900 seconds and pushed the question at a person who had made no call (Jon).
	CanReachOperator(requester Requester) error
}

// SetNotifier installs the optional notifier. Called once at daemon build, before any approval is
// requested.
func (m *ApprovalManager) SetNotifier(n ApprovalNotifier) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifier = n
}

// RecordOperatorApproval creates a request that the operator already approved, for example by
// their own instruction in chat. The create and the decision happen under one lock, so no reader
// sees a pending request and no notice asks for a decision that was already made.
//
// An operator outside approvals.approvers gets ErrApproverNotAllowed and nothing is created: no
// person refused anything, so no refused decision may be recorded.
func (m *ApprovalManager) RecordOperatorApproval(id, toolName, toolInput, sessionID, turnID string, requester Requester, operator string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.approvers != nil && !m.approvers[operator] {
		return fmt.Errorf("approval request %q: %w: %q", id, ErrApproverNotAllowed, operator)
	}
	if _, ok := m.requests[id]; ok {
		return fmt.Errorf("approval request %q already exists", id)
	}
	req := m.createLocked(id, toolName, toolInput, sessionID, turnID, requester)
	now := m.now()
	req.Status = ApprovalApproved
	req.Operator = operator
	req.DecidedAt = &now
	close(req.done)
	if m.persister != nil {
		m.persister.Decide(id, string(ApprovalApproved), operator)
		// The caller executes the tool on THIS goroutine the moment we return true. Claim the
		// row here so the resume reconciler cannot also run it: an approved row with no claim
		// is exactly what ListApprovedUnresumed returns, and the reconciler seeds the approved
		// call and re-runs the turn. Without this the operator's chat instruction sends the
		// mail twice.
		m.persister.ClaimConsumed(id)
	}
	return nil
}

// Renotify sends the notice of a pending request again (KOP-310). The daemon calls it when an
// answer arrives on a channel that cannot decide, such as email: the answer is data, and the
// question is asked again where it can be answered. It reports false when the request is not
// pending here or no notifier is installed.
func (m *ApprovalManager) Renotify(id string) bool {
	m.mu.Lock()
	req, ok := m.requests[id]
	notifier := m.notifier
	if !ok || req.Status != ApprovalPending || notifier == nil {
		m.mu.Unlock()
		return false
	}
	pending := *req
	m.mu.Unlock()
	notifier.NotifyPending(pending)
	return true
}
