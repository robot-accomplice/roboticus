package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Confirmation values on agency_decisions.confirmation, and the outcome that marks a decision
// waiting for one.
const (
	ConfirmationConfirmed      = "confirmed"
	ConfirmationDeclined       = "declined"
	OutcomePendingConfirmation = "pending_confirmation"
)

// ErrNotAwaitingConfirmation is returned when a decision was already answered or never asked.
var ErrNotAwaitingConfirmation = errors.New("decision is not waiting for confirmation")

// agencyStoredTime is the layout of agency_decisions.created_at.
const agencyStoredTime = "2006-01-02 15:04:05"

// ResolveDecisionID returns the decision whose id is prefix, or the one whose id starts with it.
func (r *AgencyRepository) ResolveDecisionID(ctx context.Context, prefix string) (string, error) {
	return resolveIDPrefix(ctx, r.q, "agency_decisions", prefix)
}

const decisionColumns = `id, candidate_id, summary, scope, action_class, disposition, reason, evidence_json, config_json, COALESCE(basis_json, '{}'), outcome, created_at`

func scanDecision(sc interface{ Scan(...any) error }) (AgencyDecisionRecord, error) {
	var d AgencyDecisionRecord
	err := sc.Scan(&d.ID, &d.CandidateID, &d.Summary, &d.Scope, &d.ActionClass, &d.Disposition,
		&d.Reason, &d.EvidenceJSON, &d.ConfigJSON, &d.BasisJSON, &d.Outcome, &d.CreatedAt)
	return d, err
}

// DecisionByID returns one decision.
func (r *AgencyRepository) DecisionByID(ctx context.Context, id string) (AgencyDecisionRecord, error) {
	return scanDecision(r.q.QueryRowContext(ctx, `SELECT `+decisionColumns+` FROM agency_decisions WHERE id = ?`, id))
}

// PendingConfirmations returns the newest unanswered decision of each candidate that waits for
// confirmation. Each cycle records a new decision for a candidate, so only the newest counts.
func (r *AgencyRepository) PendingConfirmations(ctx context.Context, limit int) ([]AgencyDecisionRecord, error) {
	rows, err := r.q.QueryContext(ctx, `
		SELECT `+decisionColumns+` FROM agency_decisions d
		 WHERE outcome = ? AND confirmation = ''
		   AND created_at = (SELECT MAX(created_at) FROM agency_decisions WHERE candidate_id = d.candidate_id)
		 ORDER BY created_at DESC LIMIT ?`, OutcomePendingConfirmation, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AgencyDecisionRecord
	for rows.Next() {
		d, err := scanDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetConfirmation records the principal's answer on a decision that waits for one. Only an
// unanswered decision matches, so two answers cannot both succeed.
func (r *AgencyRepository) SetConfirmation(ctx context.Context, id, confirmation, reason string) error {
	res, err := r.q.ExecContext(ctx, `
		UPDATE agency_decisions SET confirmation = ?, confirmation_reason = ?
		 WHERE id = ? AND outcome = ? AND confirmation = ''`, confirmation, reason, id, OutcomePendingConfirmation)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotAwaitingConfirmation
	}
	return nil
}

// ClassAnswerCount is the principal's confirmations and declines in one action class.
type ClassAnswerCount struct {
	ActionClass         string
	Confirmed, Declined int
}

// AnswersSince counts confirmations and declines per action class since the given time.
func (r *AgencyRepository) AnswersSince(ctx context.Context, since time.Time) ([]ClassAnswerCount, error) {
	rows, err := r.q.QueryContext(ctx, `
		SELECT action_class,
		       SUM(CASE WHEN confirmation = 'confirmed' THEN 1 ELSE 0 END),
		       SUM(CASE WHEN confirmation = 'declined' THEN 1 ELSE 0 END)
		  FROM agency_decisions
		 WHERE confirmation IN ('confirmed', 'declined') AND created_at >= ?
		 GROUP BY action_class ORDER BY action_class`, since.UTC().Format(agencyStoredTime))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ClassAnswerCount
	for rows.Next() {
		var c ClassAnswerCount
		if err := rows.Scan(&c.ActionClass, &c.Confirmed, &c.Declined); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Grant request statuses.
const (
	GrantPending = "pending"
	GrantGranted = "granted"
	GrantDenied  = "denied"
	GrantRevoked = "revoked"
)

// AgencyGrantRequest is one request by the agent to act alone in one action class.
type AgencyGrantRequest struct {
	ID, ActionClass, Status, Reason string
	Confirmed, Declined             int
	CreatedAt                       int64
}

// InsertGrantRequest records a new pending request and returns its id.
func (r *AgencyRepository) InsertGrantRequest(ctx context.Context, class string, confirmed, declined int) (string, error) {
	id := NewID()
	_, err := r.q.ExecContext(ctx, `
		INSERT INTO agency_grant_requests (id, action_class, confirmed, declined, status, created_at)
		VALUES (?, ?, ?, ?, 'pending', ?)`, id, class, confirmed, declined, time.Now().UnixMilli())
	return id, err
}

// ResolveGrantRequestID returns the request whose id is prefix, or the one whose id starts with it.
func (r *AgencyRepository) ResolveGrantRequestID(ctx context.Context, prefix string) (string, error) {
	return resolveIDPrefix(ctx, r.q, "agency_grant_requests", prefix)
}

// GrantRequest returns one request.
func (r *AgencyRepository) GrantRequest(ctx context.Context, id string) (AgencyGrantRequest, error) {
	var g AgencyGrantRequest
	err := r.q.QueryRowContext(ctx, `
		SELECT id, action_class, confirmed, declined, status, reason, created_at
		  FROM agency_grant_requests WHERE id = ?`, id).
		Scan(&g.ID, &g.ActionClass, &g.Confirmed, &g.Declined, &g.Status, &g.Reason, &g.CreatedAt)
	return g, err
}

// PendingGrantRequests lists the requests that wait for the principal.
func (r *AgencyRepository) PendingGrantRequests(ctx context.Context) ([]AgencyGrantRequest, error) {
	rows, err := r.q.QueryContext(ctx, `
		SELECT id, action_class, confirmed, declined, status, reason, created_at
		  FROM agency_grant_requests WHERE status = 'pending' ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AgencyGrantRequest
	for rows.Next() {
		var g AgencyGrantRequest
		if err := rows.Scan(&g.ID, &g.ActionClass, &g.Confirmed, &g.Declined, &g.Status, &g.Reason, &g.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// BlockedGrantClasses returns the classes with a pending request, or a request denied or
// revoked since the given time: the agent does not ask again inside that window.
func (r *AgencyRepository) BlockedGrantClasses(ctx context.Context, since time.Time) (map[string]bool, error) {
	rows, err := r.q.QueryContext(ctx, `
		SELECT DISTINCT action_class FROM agency_grant_requests
		 WHERE status = 'pending' OR (status IN ('denied', 'revoked') AND COALESCE(decided_at, created_at) >= ?)`,
		since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out[c] = true
	}
	return out, rows.Err()
}

// ErrGrantNotPending is returned when a request was already answered.
var ErrGrantNotPending = errors.New("grant request is not pending")

// DecideGrantRequest records the principal's answer on a pending request.
func (r *AgencyRepository) DecideGrantRequest(ctx context.Context, id, status, reason string) error {
	res, err := r.q.ExecContext(ctx, `
		UPDATE agency_grant_requests SET status = ?, reason = ?, decided_at = ?
		 WHERE id = ? AND status = 'pending'`, status, reason, time.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrGrantNotPending
	}
	return nil
}

// RevokeGrantedRequests marks the granted requests of a class as revoked.
func (r *AgencyRepository) RevokeGrantedRequests(ctx context.Context, class, reason string) error {
	_, err := r.q.ExecContext(ctx, `
		UPDATE agency_grant_requests SET status = 'revoked', reason = ?, decided_at = ?
		 WHERE action_class = ? AND status = 'granted'`, reason, time.Now().UnixMilli(), class)
	return err
}

// AnswerGrantRequest records the principal's answer on a pending request. A grant also writes
// the granted bound of the class, in the same transaction, so a granted request always has its
// bound and a refused one never does. It returns the request.
func AnswerGrantRequest(ctx context.Context, store *Store, id string, grant bool, reason, boundScenario, boundPosture, boundSource string) (AgencyGrantRequest, error) {
	var g AgencyGrantRequest
	err := store.InTx(ctx, func(tx *sql.Tx) error {
		repo := NewAgencyRepository(tx)
		var err error
		if g, err = repo.GrantRequest(ctx, id); err != nil {
			return err
		}
		status := GrantDenied
		if grant {
			status = GrantGranted
		}
		if err := repo.DecideGrantRequest(ctx, id, status, reason); err != nil {
			return err
		}
		g.Status = status
		if !grant {
			return nil
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO agency_bounds (scenario_id, action_class, posture, source, updated_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(scenario_id) DO UPDATE SET
				action_class = excluded.action_class, posture = excluded.posture,
				source = excluded.source, updated_at = excluded.updated_at`,
			boundScenario, g.ActionClass, boundPosture, boundSource, time.Now().UnixMilli())
		return err
	})
	return g, err
}

// RevokeGrant removes the granted bound of a class and marks its granted requests revoked, in
// one transaction. It reports whether a grant existed.
func RevokeGrant(ctx context.Context, store *Store, class, boundScenario, reason string) (bool, error) {
	var removed bool
	err := store.InTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM agency_bounds WHERE scenario_id = ?`, boundScenario)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		removed = n > 0
		return NewAgencyRepository(tx).RevokeGrantedRequests(ctx, class, reason)
	})
	return removed, err
}
