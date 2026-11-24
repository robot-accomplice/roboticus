package policy

import (
	"time"

	"kopos/internal/approvalstate"
)

// RestorePendingApproval puts one durable row back into the in-memory projection.
//
// IT IS THE ONE REHYDRATION POINT. The chat decision path and the operator surfaces both call it,
// so the parse of the stored timestamp and the shape of a restored request are decided once. It
// adapts ApprovalManager to approvalstate.Service, so policy keeps its rule of never importing db.
func (m *ApprovalManager) RestorePendingApproval(p approvalstate.PendingApproval) {
	m.RestorePending(p.ID, p.ToolName, p.ToolInput, p.SessionID,
		Requester{SenderID: p.RequesterSenderID, Platform: p.RequesterPlatform},
		ParseApprovalTime(p.TimeoutAt))
}

// ParseApprovalTime reads a stored timestamp. An unreadable value gives the zero time, which
// leaves the request expired rather than extending it: the stored row, not this parse, decides
// how long a request lives.
func ParseApprovalTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

var _ approvalstate.Service = (*ApprovalManager)(nil)
