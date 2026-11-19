package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Outbound write statuses and attempt outcomes. They match the CHECK constraints in migration 110.
const (
	OutboundPending    = "pending"
	OutboundInFlight   = "in_flight"
	OutboundSucceeded  = "succeeded"
	OutboundDeadLetter = "dead_letter"

	AttemptSucceeded = "succeeded"
	AttemptFailed    = "failed"
)

// DefaultOutboundMaxAttempts applies when a write is enqueued without its own limit. A zero limit
// would dead-letter the write on its first failure, which no caller means.
const DefaultOutboundMaxAttempts = 5

// OutboundLease is how long a claimed write stays in_flight before another worker may take it. A
// worker that died mid-write would otherwise strand the row, while a live worker's row must not be
// claimed twice: a double write to an external system is worse than a late one.
const OutboundLease = 5 * time.Minute

// outboundTimeLayout is the format SQLite's datetime('now') writes, so values compare as text.
const outboundTimeLayout = "2006-01-02 15:04:05"

// OutboundWrite is a row of outbound_write_queue.
type OutboundWrite struct {
	ID             string
	Target         string
	Payload        string
	IdempotencyKey string
	Status         string
	Attempts       int
	MaxAttempts    int
	NextRetryAt    string
	LastError      string
	CreatedAt      string
}

// OutboundAttempt is one row of the per-attempt trail.
type OutboundAttempt struct {
	WriteID   string
	AttemptNo int
	Outcome   string
	Error     string
	CreatedAt string
}

// OutboundWriteRepository holds writes to external systems until the target accepts them.
type OutboundWriteRepository struct {
	q Querier

	// OnDeadLetter is called with the write that has just exhausted its attempts. It is the
	// mechanism that lets an operator surface report a dead letter without polling; which
	// surface subscribes, and what it does, is the caller's policy. A nil value disables it,
	// so the queue works unchanged with no subscriber.
	OnDeadLetter func(OutboundWrite)
}

// NewOutboundWriteRepository creates an outbound write repository.
func NewOutboundWriteRepository(q Querier) *OutboundWriteRepository {
	return &OutboundWriteRepository{q: q}
}

func formatOutboundTime(t time.Time) string {
	return t.UTC().Format(outboundTimeLayout)
}

const outboundWriteColumns = `id, target, payload, idempotency_key, status, attempts, max_attempts,
	next_retry_at, COALESCE(last_error,''), created_at`

type outboundScanner interface{ Scan(dest ...any) error }

func scanOutboundWrite(s outboundScanner) (OutboundWrite, error) {
	var w OutboundWrite
	err := s.Scan(&w.ID, &w.Target, &w.Payload, &w.IdempotencyKey, &w.Status,
		&w.Attempts, &w.MaxAttempts, &w.NextRetryAt, &w.LastError, &w.CreatedAt)
	return w, err
}

// Enqueue inserts a pending write and returns its id. A repeated non-empty idempotency key is
// rejected by the database.
func (r *OutboundWriteRepository) Enqueue(ctx context.Context, w OutboundWrite) (string, error) {
	if w.Target == "" {
		return "", errors.New("db: outbound write needs a target")
	}
	if w.ID == "" {
		w.ID = NewID()
	}
	if w.MaxAttempts <= 0 {
		w.MaxAttempts = DefaultOutboundMaxAttempts
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO outbound_write_queue (id, target, payload, idempotency_key, max_attempts)
		 VALUES (?, ?, ?, ?, ?)`,
		w.ID, w.Target, w.Payload, w.IdempotencyKey, w.MaxAttempts)
	return w.ID, err
}

// GetByID returns the write, or nil when it does not exist.
func (r *OutboundWriteRepository) GetByID(ctx context.Context, id string) (*OutboundWrite, error) {
	w, err := scanOutboundWrite(r.q.QueryRowContext(ctx,
		`SELECT `+outboundWriteColumns+` FROM outbound_write_queue WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// ClaimDue takes up to limit writes that are due at now and marks each in_flight, counting the
// attempt. Each claim is one conditional UPDATE, so two workers racing for a row cannot both win it.
// An in_flight row is due again only once its lease has run out.
func (r *OutboundWriteRepository) ClaimDue(ctx context.Context, now time.Time, limit int) ([]OutboundWrite, error) {
	nowText := formatOutboundTime(now)
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+outboundWriteColumns+` FROM outbound_write_queue
		 WHERE status IN ('pending','in_flight') AND next_retry_at <= ?
		 ORDER BY next_retry_at ASC LIMIT ?`, nowText, limit)
	if err != nil {
		return nil, err
	}
	var due []OutboundWrite
	for rows.Next() {
		w, err := scanOutboundWrite(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		due = append(due, w)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	var claimed []OutboundWrite
	leaseEnd := formatOutboundTime(now.Add(OutboundLease))
	for _, w := range due {
		res, err := r.q.ExecContext(ctx,
			`UPDATE outbound_write_queue
			 SET status = 'in_flight', attempts = attempts + 1, next_retry_at = ?
			 WHERE id = ? AND status = ? AND next_retry_at = ?`,
			leaseEnd, w.ID, w.Status, w.NextRetryAt)
		if err != nil {
			return claimed, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			// A row claimed while it was ALREADY in_flight is one whose lease expired: the worker
			// holding it died, or overran, and never recorded an outcome. Without this row the
			// trail just skips an attempt number, and the gap does not say why. Record the
			// abandoned attempt as failed, with the cause named, so the history can be read after
			// the fact. The attempt number is free because the dead worker never wrote it, and
			// RecordSuccess/RecordFailure now refuse its late write.
			if w.Status == OutboundInFlight {
				if err := insertAttempt(ctx, r.q, w.ID, w.Attempts, AttemptFailed, outboundLeaseExpiredError); err != nil {
					return claimed, err
				}
			}
			w.Status, w.Attempts, w.NextRetryAt = OutboundInFlight, w.Attempts+1, leaseEnd
			claimed = append(claimed, w)
		}
	}
	return claimed, nil
}

// write runs fn in one transaction when the repo holds a *Store, so a queue transition and its
// attempt row commit together. When the Querier is already a transaction the caller owns atomicity.
func (r *OutboundWriteRepository) write(ctx context.Context, fn func(q Querier) error) error {
	if store, ok := r.q.(*Store); ok {
		return store.InTx(ctx, func(tx *sql.Tx) error { return fn(tx) })
	}
	return fn(r.q)
}

// outboundLeaseExpiredError is the recorded cause of an attempt whose worker never came back.
const outboundLeaseExpiredError = "lease expired: the worker did not record an outcome"

// checkClaim verifies that the caller still holds the claim it is recording an outcome for, and
// returns the attempt number to write.
//
// It takes the attempt number from the CALLER'S claim and checks it against the live row, instead of
// reading the live row and trusting it. A worker that overruns its lease comes back to a row another
// worker has since claimed and incremented. Deriving the number there would file the dead worker's
// outcome under the LIVE worker's attempt, so the trail would show the wrong attempt failing and the
// live attempt would lose its own record. The stale write is refused instead; ClaimDue has already
// recorded the abandoned attempt with its real cause.
func checkClaim(ctx context.Context, q Querier, id string, claimedAttempt int) (int, error) {
	var status string
	var attempts int
	err := q.QueryRowContext(ctx,
		`SELECT status, attempts FROM outbound_write_queue WHERE id = ?`, id).Scan(&status, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("db: outbound write %q not found", id)
	}
	if err != nil {
		return 0, err
	}
	if status != OutboundInFlight {
		return 0, fmt.Errorf("db: outbound write %q is %s, not in_flight", id, status)
	}
	if attempts != claimedAttempt {
		return 0, fmt.Errorf("db: outbound write %q is on attempt %d, caller holds a stale claim on attempt %d",
			id, attempts, claimedAttempt)
	}
	return attempts, nil
}

func insertAttempt(ctx context.Context, q Querier, id string, attemptNo int, outcome, errMsg string) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO outbound_write_attempts (id, write_id, attempt_no, outcome, error)
		 VALUES (?, ?, ?, ?, ?)`, NewID(), id, attemptNo, outcome, errMsg)
	return err
}

// RecordSuccess marks a claimed write succeeded and records the attempt. claimedAttempt is the
// Attempts value ClaimDue returned to this caller; a stale claim is refused.
func (r *OutboundWriteRepository) RecordSuccess(ctx context.Context, id string, claimedAttempt int) error {
	return r.write(ctx, func(q Querier) error {
		attemptNo, err := checkClaim(ctx, q, id, claimedAttempt)
		if err != nil {
			return err
		}
		if err := insertAttempt(ctx, q, id, attemptNo, AttemptSucceeded, ""); err != nil {
			return err
		}
		_, err = q.ExecContext(ctx,
			`UPDATE outbound_write_queue SET status = 'succeeded', last_error = NULL WHERE id = ?`, id)
		return err
	})
}

// RecordFailure records a failed attempt, then either reschedules the write after its backoff or
// dead-letters it once the attempt limit is reached. claimedAttempt is the Attempts value ClaimDue
// returned to this caller; a stale claim is refused.
func (r *OutboundWriteRepository) RecordFailure(ctx context.Context, id, errMsg string, now time.Time, claimedAttempt int) error {
	return r.write(ctx, func(q Querier) error {
		attemptNo, err := checkClaim(ctx, q, id, claimedAttempt)
		if err != nil {
			return err
		}
		if err := insertAttempt(ctx, q, id, attemptNo, AttemptFailed, errMsg); err != nil {
			return err
		}
		_, err = q.ExecContext(ctx,
			`UPDATE outbound_write_queue
			 SET last_error = ?,
			     next_retry_at = ?,
			     status = CASE WHEN attempts >= max_attempts THEN 'dead_letter' ELSE 'pending' END
			 WHERE id = ?`,
			errMsg, formatOutboundTime(now.Add(OutboundBackoff(attemptNo))), id)
		return err
	})
}

// Attempts returns the attempt trail of a write, oldest first.
func (r *OutboundWriteRepository) Attempts(ctx context.Context, id string) ([]OutboundAttempt, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT write_id, attempt_no, outcome, error, created_at
		 FROM outbound_write_attempts WHERE write_id = ? ORDER BY attempt_no ASC`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []OutboundAttempt
	for rows.Next() {
		var a OutboundAttempt
		if err := rows.Scan(&a.WriteID, &a.AttemptNo, &a.Outcome, &a.Error, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ReplayDeadLetter makes a dead-lettered write due again and returns the number requeued (0 when the
// write is not dead-lettered). attempts is kept so the trail stays in order, which means a replayed
// write gets one more attempt and dead-letters again at once if the target is still failing.
func (r *OutboundWriteRepository) ReplayDeadLetter(ctx context.Context, id string, now time.Time) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE outbound_write_queue SET status = 'pending', last_error = NULL, next_retry_at = ?
		 WHERE id = ? AND status = 'dead_letter'`, formatOutboundTime(now), id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ReplayAllDeadLetters requeues every dead-lettered write and returns the number requeued.
func (r *OutboundWriteRepository) ReplayAllDeadLetters(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE outbound_write_queue SET status = 'pending', last_error = NULL, next_retry_at = ?
		 WHERE status = 'dead_letter'`, formatOutboundTime(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
