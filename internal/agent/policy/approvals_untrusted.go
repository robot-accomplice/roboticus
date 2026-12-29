// Code organization: the turn-taint flag on an approval request (KOP-311), split from approvals.go
// to honor the 500-line cap.
package policy

// UntrustedArgument names the span of a tool argument that also appears in untrusted text, and
// the tool that returned that text.
type UntrustedArgument struct {
	Span   string `json:"span,omitempty"`
	Source string `json:"source,omitempty"`
}

// RequestFlaggedApproval is RequestApproval for a call the turn-taint gate held. The flag rides
// on the request to the notifier, so the notice can quote the untrusted span.
func (m *ApprovalManager) RequestFlaggedApproval(id, toolName, toolInput, sessionID, turnID string, requester Requester, flag UntrustedArgument) *ApprovalRequest {
	m.mu.Lock()
	req := m.createLocked(id, toolName, toolInput, sessionID, turnID, requester)
	req.Untrusted = flag
	notifier := m.notifier
	// FAIL CLOSED WHEN NOBODY CAN BE TOLD. If no operator can receive the notice, no operator
	// can decide, so the request can only run out its approvals.timeout_seconds. Measured on
	// loyd 2026-11-20: two gated calls stalled for 15 and 30 minutes and ended in a timeout
	// that named nothing. Denying here turns a silent stall into an immediate, named refusal
	// that the model and the operator both see (Jon, 2026-11-20).
	//
	// Reachability is a CONFIGURATION question, not a network one: it asks whether an operator
	// identity exists and whether an adapter is registered for it. No send happens here, so the
	// gate pays no round trip, and a channel that is up but slow still gets the notice below.
	if notifier != nil {
		if err := notifier.CanReachOperator(requester); err != nil {
			m.denyUndeliverableLocked(req, err)
			m.mu.Unlock()
			return req
		}
	}
	pending := *req
	m.mu.Unlock()
	// The notice is sent outside the lock: a slow channel must not stall every gate and decision.
	if notifier != nil {
		notifier.NotifyPending(pending)
	}
	return req
}
