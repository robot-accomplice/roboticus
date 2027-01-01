// Package approvaldb adapts the db approval store to the approvalstate ports. It holds only the
// mapping between db rows and approvalstate types, so neither db nor approvalstate imports the
// other (KOP-452).
package approvaldb

import (
	"context"

	"roboticus/internal/approvalstate"
	"roboticus/internal/db"
)

// Approvals adapts db.ApprovalsRepository to approvalstate.PendingSource.
type Approvals struct{ repo *db.ApprovalsRepository }

// New returns the adapter over the approvals table.
func New(q db.Querier) Approvals {
	return Approvals{repo: db.NewApprovalsRepository(q)}
}

// ListPendingApprovals returns the pending queue as the shared projection type.
func (a Approvals) ListPendingApprovals(ctx context.Context) ([]approvalstate.PendingApproval, error) {
	rows, err := a.repo.ListPending(ctx)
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

var _ approvalstate.PendingSource = Approvals{}
