// Code organization: part of package policy, split from approvals.go by responsibility (telling the
// operator about a request, and recording an approval the operator gave outside the API).
package policy

import "fmt"

// ApprovalNotifier tells the operator that a request waits on them. It receives a copy, so it
// never reads the request while the manager changes it. A failed notice must not fail the request.
type ApprovalNotifier interface {
	NotifyPending(req ApprovalRequest)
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
	}
	return nil
}
