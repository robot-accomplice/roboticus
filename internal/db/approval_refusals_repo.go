package db

import (
	"context"
	"strings"
)

// Reasons a decision was refused (KOP-310). Centralized so the writers and a reader of the trail
// use the same words.
const (
	// RefusalNotPending: the request is decided, timed out, or unknown. A second press of a
	// button, or a replayed one, lands here.
	RefusalNotPending = "not_pending"
	// RefusalNotOperator: the presser or answerer does not resolve to operator authority.
	RefusalNotOperator = "not_operator"
	// RefusalNotApprover: an operator outside approvals.approvers (KOP-374).
	RefusalNotApprover = "not_in_approvers"
	// RefusalChannelCannotDecide: the answer arrived on a channel that cannot decide (email).
	RefusalChannelCannotDecide = "channel_cannot_decide"
)

// ApprovalRefusal is one refused approval decision.
type ApprovalRefusal struct {
	// ApprovalID is empty when the attempt named no waiting request.
	ApprovalID string
	// PressToken is the name a button press carried. Empty for a typed answer.
	PressToken string
	// Attempted is "approved" or "denied".
	Attempted string
	Channel   string
	Actor     string
	Reason    string
}

// RecordApprovalRefusal appends one refusal to approval_decision_refusals. It is the audit trail
// only; the decision of record stays on approval_requests.
func (r *ApprovalsRepository) RecordApprovalRefusal(ctx context.Context, ref ApprovalRefusal) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO approval_decision_refusals (id, approval_id, press_token, attempted, channel, actor, reason)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		NewID(), nullIfEmpty(strings.TrimSpace(ref.ApprovalID)), nullIfEmpty(ref.PressToken), ref.Attempted,
		nullIfEmpty(strings.TrimSpace(ref.Channel)), nullIfEmpty(strings.TrimSpace(ref.Actor)), ref.Reason)
	return err
}
