package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"roboticus/internal/core"
)

// ApprovalRow represents a row in the approval_requests table.
type ApprovalRow struct {
	ID        string
	ToolName  string
	ToolInput string
	SessionID string
	// RequesterSenderID/Platform/ChatID identify WHO asked for this approval (DecidedBy is who
	// approved it). The reconciler rebuilds the original requester's security claim from these on
	// resume: the resume CONTINUES that turn, so it must carry that turn's authority. Empty means
	// unknown (a row predating migration 091) and must not be treated as a real sender.
	RequesterSenderID string
	RequesterPlatform string
	// MatchedRule names the [[approvals.rules]] entry that caused this approval. Empty means the
	// gated_tools name list caused it (or the row predates migration 104). Read by the operator-
	// facing queries only (Get, ListPending): the resume queries rebuild a turn rather than
	// display it, so they do not carry it.
	MatchedRule string
	// PageBinding is the sanitized browser page (scheme://host/path) observed when a
	// page-bound browser actuation approval was parked (KOP-170).
	PageBinding string
	Status      string // "pending", "approved", "denied", "timed_out"
	DecidedBy   string
	DecidedAt   time.Time // zero until a decision
	TimeoutAt   time.Time
	CreatedAt   time.Time
	// ResumeError is non-empty when a claimed resume failed to complete (the dead-letter marker);
	// populated only by ListStrandedResumes.
	ResumeError string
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
		`INSERT INTO approval_requests (id, tool_name, tool_input, session_id, status, timeout_at,
		                               requester_sender_id, requester_platform, matched_rule)
		 VALUES (?, ?, ?, ?, 'pending', ?, ?, ?, ?)`,
		row.ID, row.ToolName, row.ToolInput, row.SessionID, EpochMs(row.TimeoutAt),
		row.RequesterSenderID, row.RequesterPlatform, row.MatchedRule)
	return err
}

// ListPending returns all pending approval requests ordered by creation time.
func (r *ApprovalsRepository) ListPending(ctx context.Context) ([]ApprovalRow, error) {
	return r.listByStatus(ctx, "pending")
}

// SetPageBinding persists the sanitized browser page binding observed when a
// page-bound browser actuation approval was parked (KOP-170).
func (r *ApprovalsRepository) SetPageBinding(ctx context.Context, id, pageBinding string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests SET page_binding = ? WHERE id = ?`,
		pageBinding, id)
	return err
}

// Get retrieves a single approval request by ID. Returns nil if not found.
func (r *ApprovalsRepository) Get(ctx context.Context, id string) (*ApprovalRow, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT id, tool_name, tool_input, COALESCE(session_id, ''), status,
		        COALESCE(requester_sender_id, ''), COALESCE(requester_platform, ''),
		        COALESCE(decided_by, ''), decided_at, timeout_at, created_at,
		        COALESCE(matched_rule, ''), COALESCE(page_binding, '')
		 FROM approval_requests WHERE id = ?`, id)
	var a ApprovalRow
	var ts approvalTimes
	err := row.Scan(&a.ID, &a.ToolName, &a.ToolInput, &a.SessionID, &a.Status,
		&a.RequesterSenderID, &a.RequesterPlatform,
		&a.DecidedBy, &ts.decided, &ts.timeout, &ts.created, &a.MatchedRule, &a.PageBinding)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ts.into(&a)
	return &a, nil
}

// Approve marks a request as approved by the given reviewer.
func (r *ApprovalsRepository) Approve(ctx context.Context, id, decidedBy string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests
		 SET status = 'approved', decided_by = ?, decided_at = ?
		 WHERE id = ?`,
		decidedBy, EpochMs(time.Now()), id)
	return err
}

// Deny marks a request as denied by the given reviewer.
func (r *ApprovalsRepository) Deny(ctx context.Context, id, decidedBy string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests
		 SET status = 'denied', decided_by = ?, decided_at = ?
		 WHERE id = ?`,
		decidedBy, EpochMs(time.Now()), id)
	return err
}

// Decide records a terminal decision (approved / denied / timed_out) for a request,
// stamping the reviewer and decision time. One method covers every terminal status so
// the approval manager mirrors its in-memory transition with a single call.
func (r *ApprovalsRepository) Decide(ctx context.Context, id, status, decidedBy string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests
		 SET status = ?, decided_by = ?, decided_at = ?
		 WHERE id = ?`,
		status, decidedBy, EpochMs(time.Now()), id)
	return err
}

// ExpireOverduePending marks pending requests PAST THEIR TIMEOUT as timed_out, and returns the
// number reconciled. The reconciler calls it on every sweep.
//
// The timeout_at predicate is the whole point. Under yield-resume a pending row is a suspended
// turn still waiting for the operator, so a blanket expiry would kill live work. This used to be
// a blanket expiry run once at startup, which was correct only while a pending turn could not
// survive a restart at all; that model is gone.
//
// It is also the only thing that expires a pending request whose in-memory entry did not survive a
// restart. The manager expires its own warm entries; this covers the cold ones, so an approval the
// operator never answers cannot strand its turn forever.
//
// timeout_at is INTEGER epoch ms (migration 196), so one integer compare against now is exact.
// Before 196 it was RFC3339 text, which does not sort against datetime('now') text.
func (r *ApprovalsRepository) ExpireOverduePending(ctx context.Context) (int64, error) {
	now := EpochMs(time.Now())
	res, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests
		 SET status = 'timed_out', decided_by = 'system', decided_at = ?
		 WHERE status = 'pending' AND timeout_at < ?`, now, now)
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
		`UPDATE approval_requests SET resumed_at = ?
		 WHERE id = ? AND status = 'approved' AND resumed_at IS NULL`, EpochMs(time.Now()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// inProcessPlaceholders and inProcessArgs render core.InProcessApprovalTools into a bound IN list.
// Built from the set rather than written out, so a sentinel added to core reaches every query here
// without anyone having to remember these two call sites.
func inProcessPlaceholders() string {
	return strings.TrimSuffix(strings.Repeat("?,", len(core.InProcessApprovalTools)), ",")
}

func inProcessArgs() []any {
	args := make([]any, 0, len(core.InProcessApprovalTools))
	for _, t := range core.InProcessApprovalTools {
		args = append(args, t)
	}
	return args
}

// In-process approvals (core.InProcessApprovalTools) are EXCLUDED from both resume queues.
// They are not gated tool calls: the loop that opened one is still running and consumes the decision
// in process, holding the run's full ReAct history. Resuming one here would synthesize a tool call
// naming a tool that does not exist, against a session rebuilt without its tool observations.
// ListApprovedUnresumed returns approved requests not yet claimed for resume — the reconciler's
// work queue. Oldest-first so suspended turns resume in approval order.
func (r *ApprovalsRepository) ListApprovedUnresumed(ctx context.Context) ([]ApprovalRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, tool_name, tool_input, COALESCE(session_id, ''), status,
		        COALESCE(requester_sender_id, ''), COALESCE(requester_platform, ''),
		        COALESCE(decided_by, ''), decided_at, timeout_at, created_at,
		        COALESCE(page_binding, '')
		 FROM approval_requests
		 WHERE status = 'approved' AND resumed_at IS NULL AND tool_name NOT IN (`+inProcessPlaceholders()+`)
		 ORDER BY created_at ASC`, inProcessArgs()...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []ApprovalRow
	for rows.Next() {
		var a ApprovalRow
		var ts approvalTimes
		if err := rows.Scan(&a.ID, &a.ToolName, &a.ToolInput, &a.SessionID, &a.Status,
			&a.RequesterSenderID, &a.RequesterPlatform,
			&a.DecidedBy, &ts.decided, &ts.timeout, &ts.created, &a.PageBinding); err != nil {
			return nil, err
		}
		ts.into(&a)
		result = append(result, a)
	}
	return result, rows.Err()
}

// ListDeniedUnresumed returns denied/timed_out requests not yet claimed for resume. A denied gated
// call's SUSPENDED turn must still be resumed so the model records the denial and DELIVERS a reply;
// otherwise the operator's "deny" (or a timeout) silently abandons the turn forever with no answer
// (ABORT AD-16). The tool is NOT executed on this resume — the loop's denied branch records the
// "not approved" result and skips it — so, unlike the approved path, re-running is side-effect-free.
func (r *ApprovalsRepository) ListDeniedUnresumed(ctx context.Context) ([]ApprovalRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, tool_name, tool_input, COALESCE(session_id, ''), status,
		        COALESCE(requester_sender_id, ''), COALESCE(requester_platform, ''),
		        COALESCE(decided_by, ''), decided_at, timeout_at, created_at
		 FROM approval_requests
		 WHERE status IN ('denied', 'timed_out') AND resumed_at IS NULL AND tool_name NOT IN (`+inProcessPlaceholders()+`)
		 ORDER BY created_at ASC`, inProcessArgs()...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []ApprovalRow
	for rows.Next() {
		var a ApprovalRow
		var ts approvalTimes
		if err := rows.Scan(&a.ID, &a.ToolName, &a.ToolInput, &a.SessionID, &a.Status,
			&a.RequesterSenderID, &a.RequesterPlatform,
			&a.DecidedBy, &ts.decided, &ts.timeout, &ts.created); err != nil {
			return nil, err
		}
		ts.into(&a)
		result = append(result, a)
	}
	return result, rows.Err()
}

// ClaimDeniedForResume atomically claims a denied/timed_out request for a single resume-and-deliver,
// mirroring ClaimApprovedForResume so concurrent/overlapping sweeps deliver the denial reply exactly once.
func (r *ApprovalsRepository) ClaimDeniedForResume(ctx context.Context, id string) (bool, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests SET resumed_at = ?
		 WHERE id = ? AND status IN ('denied', 'timed_out') AND resumed_at IS NULL`, EpochMs(time.Now()), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RecordResumeError records why a claimed resume did not complete, moving the row into the
// dead-letter queue (a non-NULL resume_error) so a permanently-stranded turn (e.g. a shutdown
// mid-resume) is visible and actionable instead of silently lost (ABORT AD-15).
func (r *ApprovalsRepository) RecordResumeError(ctx context.Context, id, msg string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests SET resume_error = ? WHERE id = ?`, msg, id)
	return err
}

// ListStrandedResumes returns rows whose resume was claimed but failed to complete (resume_error
// set) — the yield-resume dead-letter queue for operator inspection.
func (r *ApprovalsRepository) ListStrandedResumes(ctx context.Context) ([]ApprovalRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, tool_name, tool_input, COALESCE(session_id, ''), status,
		        COALESCE(requester_sender_id, ''), COALESCE(requester_platform, ''),
		        COALESCE(decided_by, ''), decided_at, timeout_at, created_at, COALESCE(resume_error, '')
		 FROM approval_requests
		 WHERE resume_error IS NOT NULL
		 ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []ApprovalRow
	for rows.Next() {
		var a ApprovalRow
		var ts approvalTimes
		if err := rows.Scan(&a.ID, &a.ToolName, &a.ToolInput, &a.SessionID, &a.Status,
			&a.RequesterSenderID, &a.RequesterPlatform,
			&a.DecidedBy, &ts.decided, &ts.timeout, &ts.created, &a.ResumeError); err != nil {
			return nil, err
		}
		ts.into(&a)
		result = append(result, a)
	}
	return result, rows.Err()
}

// ReopenForResume clears the claim (resumed_at) and the dead-letter marker (resume_error) so the
// reconciler resumes the row again. This is OPERATOR-EXPLICIT recovery: it deliberately bypasses the
// at-most-once guard (a claimed row is never auto-re-run because the approved tool may already have
// executed), so the caller must judge that re-running the approved tool is safe. Returns true when a
// stranded row was reopened.
func (r *ApprovalsRepository) ReopenForResume(ctx context.Context, id string) (bool, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE approval_requests SET resumed_at = NULL, resume_error = NULL
		 WHERE id = ? AND resume_error IS NOT NULL`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// listByStatus is a shared helper for filtering by status.
func (r *ApprovalsRepository) listByStatus(ctx context.Context, status string) ([]ApprovalRow, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, tool_name, tool_input, COALESCE(session_id, ''), status,
		        COALESCE(requester_sender_id, ''), COALESCE(requester_platform, ''),
		        COALESCE(decided_by, ''), decided_at, timeout_at, created_at,
		        COALESCE(matched_rule, '')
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
		var ts approvalTimes
		if err := rows.Scan(&a.ID, &a.ToolName, &a.ToolInput, &a.SessionID, &a.Status,
			&a.RequesterSenderID, &a.RequesterPlatform,
			&a.DecidedBy, &ts.decided, &ts.timeout, &ts.created, &a.MatchedRule); err != nil {
			return nil, err
		}
		ts.into(&a)
		result = append(result, a)
	}
	return result, rows.Err()
}

// approvalTimes receives the stored epoch-ms times of one row. decided_at is NULL until a decision.
type approvalTimes struct {
	decided          sql.NullInt64
	timeout, created int64
}

func (t approvalTimes) into(a *ApprovalRow) {
	if t.decided.Valid {
		a.DecidedAt = TimeFromEpochMs(t.decided.Int64)
	}
	a.TimeoutAt = TimeFromEpochMs(t.timeout)
	a.CreatedAt = TimeFromEpochMs(t.created)
}
