// Code organization: part of package policy, split from approvals.go by responsibility (who may
// decide a request, and the decision itself) to honor the ~500-line cap.
package policy

import (
	"errors"
	"fmt"
	"time"
)

// ErrApproverNotAllowed is returned by Approve and Deny when approvals.approvers is set and the
// operator is not in it. The request stays pending.
var ErrApproverNotAllowed = errors.New("operator is not in approvals.approvers")

// RefusedDecision records one decision the manager refused because the operator was not an approver.
type RefusedDecision struct {
	Operator  string         `json:"operator"`
	Attempted ApprovalStatus `json:"attempted"`
	At        time.Time      `json:"at"`
}

// ApprovalRefusalRecorder is the optional persister extension that records a refused decision. It is
// a separate interface so a persister that does not record refusals still satisfies ApprovalPersister.
type ApprovalRefusalRecorder interface {
	RefuseDecision(id, attempted, operator string)
}

// approverSet builds the lookup for approvals.approvers. nil means every operator may decide.
func approverSet(approvers []string) map[string]bool {
	if len(approvers) == 0 {
		return nil
	}
	set := make(map[string]bool, len(approvers))
	for _, a := range approvers {
		set[a] = true
	}
	return set
}

// refuseUnlistedLocked returns ErrApproverNotAllowed, and records the attempt, when an approvers list
// is set and operator is not in it (KOP-374). The caller holds m.mu.
//
// It refuses DENY as well as approve. A deny from outside the list would let anyone who can reach the
// API kill an operator's workflow, which is a decision the list exists to restrict.
//
// The comparison is exact. Operator ids are identities, so "Alice" is not "alice", and an empty
// operator is nobody rather than a wildcard.
//
// The refusal is kept on the request, so the approval's JSON shows it, and is sent to the persister
// when it records refusals. The request stays pending for a listed operator: a refused attempt must
// not use up the request.
//
// Limit: operator is the string the caller supplies. Until the API binds it to the authenticated
// identity (the KOP-312 note), a caller who knows a listed id can claim it. This list stops a
// mistaken or unlisted operator; it is not authentication.
func (m *ApprovalManager) refuseUnlistedLocked(id string, req *ApprovalRequest, attempted ApprovalStatus, operator string) error {
	if m.approvers == nil || m.approvers[operator] {
		return nil
	}
	req.RefusedDecisions = append(req.RefusedDecisions, RefusedDecision{
		Operator: operator, Attempted: attempted, At: m.now(),
	})
	if rec, ok := m.persister.(ApprovalRefusalRecorder); ok {
		rec.RefuseDecision(id, string(attempted), operator)
	}
	return fmt.Errorf("approval request %q: %w: %q", id, ErrApproverNotAllowed, operator)
}

// Approve marks a request as approved.
func (m *ApprovalManager) Approve(id, operator string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	req, ok := m.requests[id]
	if !ok {
		return fmt.Errorf("approval request %q not found", id)
	}
	if req.Status != ApprovalPending {
		return fmt.Errorf("request %q already decided: %s", id, req.Status)
	}
	if err := m.refuseUnlistedLocked(id, req, ApprovalApproved, operator); err != nil {
		return err
	}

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

// Deny marks a request as denied.
func (m *ApprovalManager) Deny(id, operator, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	req, ok := m.requests[id]
	if !ok {
		return fmt.Errorf("approval request %q not found", id)
	}
	if req.Status != ApprovalPending {
		return fmt.Errorf("request %q already decided: %s", id, req.Status)
	}
	if err := m.refuseUnlistedLocked(id, req, ApprovalDenied, operator); err != nil {
		return err
	}

	now := m.now()
	req.Status = ApprovalDenied
	req.Operator = operator
	req.Reason = reason
	req.DecidedAt = &now
	close(req.done)
	if m.persister != nil {
		m.persister.Decide(id, string(ApprovalDenied), operator)
	}
	return nil
}
