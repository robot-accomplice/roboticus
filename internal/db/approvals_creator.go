package db

import (
	"context"

	"kopos/internal/approvalstate"
)

// CreateApproval files a pending approval request from a gate draft and returns the id it minted.
// It adapts ApprovalsRepository to approvalstate.ApprovalCreator, so approvalstate need not import db.
func (r *ApprovalsRepository) CreateApproval(ctx context.Context, d approvalstate.ApprovalDraft) (string, error) {
	id := NewID()
	err := r.Create(ctx, ApprovalRow{
		ID: id, ToolName: d.ToolName, ToolInput: d.ToolInput, SessionID: d.SessionID, TimeoutAt: d.TimeoutAt,
		RequesterSenderID: d.RequesterSenderID, RequesterPlatform: d.RequesterPlatform,
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

var _ approvalstate.ApprovalCreator = (*ApprovalsRepository)(nil)
var _ approvalstate.ModeStore = (*AppAutonomyRepository)(nil)
