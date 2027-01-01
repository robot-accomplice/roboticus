package policy

import "roboticus/internal/approvalstate"

// RestorePendingApproval puts one durable row back into the in-memory projection.
//
// IT IS THE ONE REHYDRATION POINT. The chat decision path and the operator surfaces both call it,
// so the shape of a restored request is decided once. It adapts ApprovalManager to
// approvalstate.Service, so policy keeps its rule of never importing db.
func (m *ApprovalManager) RestorePendingApproval(p approvalstate.PendingApproval) {
	m.RestorePending(p.ID, p.ToolName, p.ToolInput, p.SessionID,
		Requester{SenderID: p.RequesterSenderID, Platform: p.RequesterPlatform},
		p.TimeoutAt)
}

var _ approvalstate.Service = (*ApprovalManager)(nil)
