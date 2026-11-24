package db

import (
	"context"

	"kopos/internal/approvalstate"
)

// ListPendingApprovals returns the pending queue as the shared projection type.
// It adapts ApprovalsRepository to approvalstate.PendingSource, so approvalstate need not import db.
func (r *ApprovalsRepository) ListPendingApprovals(ctx context.Context) ([]approvalstate.PendingApproval, error) {
	rows, err := r.ListPending(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]approvalstate.PendingApproval, 0, len(rows))
	for _, row := range rows {
		out = append(out, approvalstate.PendingApproval{
			ID: row.ID, ToolName: row.ToolName, ToolInput: row.ToolInput, SessionID: row.SessionID,
			RequesterSenderID: row.RequesterSenderID, RequesterPlatform: row.RequesterPlatform,
			TimeoutAt: row.TimeoutAt,
		})
	}
	return out, nil
}

var _ approvalstate.PendingSource = (*ApprovalsRepository)(nil)
