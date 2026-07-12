package db

import (
	"context"
	"database/sql"
	"errors"
)

// ApprovalRow represents a row in the approval_requests table.
type ApprovalRow struct {
	ID        string
	ToolName  string
	ToolInput string
	SessionID string
	Status    string // "pending", "approved", "denied", "timed_out"
	DecidedBy string
	DecidedAt string
	TimeoutAt string
	CreatedAt string
}

// ApprovalsRepository handles tool-call approval queue persistence.
type ApprovalsRepository struct {
	q Querier
}

// NewApprovalsRepository creates an approvals repository.
func NewApprovalsRepository(q Querier) *ApprovalsRepository {
	return &ApprovalsRepository{q: q}
}

// Create inserts a new pending approval request.
func (r *ApprovalsRepository) Create(ctx context.Context, row ApprovalRow) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO approval_requests (id, tool_name, tool_input, session_id, status, timeout_at)
		 VALUES (?, ?, ?, ?, 'pending', ?)`,
		row.ID, row.ToolName, row.ToolInput, row.SessionID, row.TimeoutAt)
	return err
}

// ListPending returns all pending approval requests ordered by creation time.
func (r *ApprovalsRepository) ListPending(ctx context.Context) ([]ApprovalRow, error) {
	return r.listByStatus(ctx, "pending")
}

// Get retrieves a single approval request by ID. Returns nil if not found.
func (r *ApprovalsRepository) Get(ctx context.Context, id string) (*ApprovalRow, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT id, tool_name, tool_input, COALESCE(session_id, ''), status,
		        COALESCE(decided_by, ''), COALESCE(decided_at, ''), timeout_at, created_at
		 FROM approval_requests WHERE id = ?`, id)
	var a ApprovalRow
	err := row.Scan(&a.ID, &a.ToolName, &a.ToolInput, &a.SessionID, &a.Status,
		&a.DecidedBy, &a.DecidedAt, &a.TimeoutAt, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// Approve marks a request as approved by the given reviewer.
func (r *ApprovalsRepository) Approve(ctx context.Context, id, decidedBy string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests
		 SET status = 'approved', decided_by = ?, decided_at = datetime('now')
		 WHERE id = ?`,
		decidedBy, id)
	return err
}

// Deny marks a request as denied by the given reviewer.
func (r *ApprovalsRepository) Deny(ctx context.Context, id, decidedBy string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests
		 SET status = 'denied', decided_by = ?, decided_at = datetime('now')
		 WHERE id = ?`,
		decidedBy, id)
	return err
}

// Decide records a terminal decision (approved / denied / timed_out) for a request,
// stamping the reviewer and decision time. One method covers every terminal status so
// the approval manager mirrors its in-memory transition with a single call.
func (r *ApprovalsRepository) Decide(ctx context.Context, id, status, decidedBy string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests
		 SET status = ?, decided_by = ?, decided_at = datetime('now')
		 WHERE id = ?`,
		status, decidedBy, id)
	return err
}

// ExpirePending marks every still-pending request as timed_out. Called once at daemon
// start: in the synchronous approval model a pending request's turn does not survive a
// restart, so leftover pendings are orphaned and must not linger as false "waiting"
// rows. Returns the number reconciled. (Re-entrant resume replaces this in a later
// increment.)
func (r *ApprovalsRepository) ExpirePending(ctx context.Context) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests
		 SET status = 'timed_out', decided_by = 'restart', decided_at = datetime('now')
		 WHERE status = 'pending'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ClaimApprovedForResume atomically claims an approved request for a SINGLE resume: it stamps
// resumed_at only when the request is approved and not yet claimed. Returns true when THIS
// caller won the claim (RowsAffected==1), false when it was already claimed or is not approved.
// This is the idempotency guard for yield-resume: concurrent reconciler sweeps (or an approval
// event racing the periodic sweep) resume a suspended turn exactly once. Used instead of
// "result-message present" because the reloaded session projection drops tool messages.
func (r *ApprovalsRepository) ClaimApprovedForResume(ctx context.Context, id string) (bool, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests SET resumed_at = datetime('now')
		 WHERE id = ? AND status = 'approved' AND resumed_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ReleaseResumeClaim clears resumed_at so a failed resume attempt can be retried by a later
// sweep. Called when the reconstructed turn errors before completing, so a transient failure
// (e.g. the model provider was down) does not strand an approved workflow as permanently
// "resumed" without ever having run.
func (r *ApprovalsRepository) ReleaseResumeClaim(ctx context.Context, id string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests SET resumed_at = NULL WHERE id = ?`, id)
	return err
}

// ListApprovedUnresumed returns approved requests not yet claimed for resume — the reconciler's
// work queue. Oldest-first so suspended turns resume in approval order.
func (r *ApprovalsRepository) ListApprovedUnresumed(ctx context.Context) ([]ApprovalRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, tool_name, tool_input, COALESCE(session_id, ''), status,
		        COALESCE(decided_by, ''), COALESCE(decided_at, ''), timeout_at, created_at
		 FROM approval_requests
		 WHERE status = 'approved' AND resumed_at IS NULL
		 ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []ApprovalRow
	for rows.Next() {
		var a ApprovalRow
		if err := rows.Scan(&a.ID, &a.ToolName, &a.ToolInput, &a.SessionID, &a.Status,
			&a.DecidedBy, &a.DecidedAt, &a.TimeoutAt, &a.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

// listByStatus is a shared helper for filtering by status.
func (r *ApprovalsRepository) listByStatus(ctx context.Context, status string) ([]ApprovalRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, tool_name, tool_input, COALESCE(session_id, ''), status,
		        COALESCE(decided_by, ''), COALESCE(decided_at, ''), timeout_at, created_at
		 FROM approval_requests
		 WHERE status = ?
		 ORDER BY created_at ASC`, status)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []ApprovalRow
	for rows.Next() {
		var a ApprovalRow
		if err := rows.Scan(&a.ID, &a.ToolName, &a.ToolInput, &a.SessionID, &a.Status,
			&a.DecidedBy, &a.DecidedAt, &a.TimeoutAt, &a.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}
