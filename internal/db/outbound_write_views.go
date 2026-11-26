// Code organization: part of package db, split from outbound_write_repo.go. The repository owns
// the state transitions of one write; this file owns the whole-queue reads an operator needs and
// the one deletion that is safe to run against the queue.
package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrUnknownOutboundStatus is returned when a caller asks to list a status the queue does not
// use. It is reported rather than answered with no rows, so a bad route parameter reads as a
// bad request instead of an empty queue.
var ErrUnknownOutboundStatus = errors.New("db: unknown outbound write status")

// DefaultOutboundListLimit bounds a list that names no limit.
const DefaultOutboundListLimit = 50

// outboundListableStatuses are the statuses a caller may list. An unlisted value is refused
// rather than passed to SQL, so a typo in a route parameter cannot return the wrong rows or
// widen a query past the statuses this surface is meant to expose.
var outboundListableStatuses = map[string]bool{
	OutboundPending:    true,
	OutboundInFlight:   true,
	OutboundSucceeded:  true,
	OutboundDeadLetter: true,
}

// ListByStatus returns the writes in one status, newest first. It replaces the per-status list
// methods so every outbound read goes through one query and one scanner.
func (r *OutboundWriteRepository) ListByStatus(ctx context.Context, status string, limit int) ([]OutboundWrite, error) {
	if !outboundListableStatuses[status] {
		return nil, ErrUnknownOutboundStatus
	}
	if limit <= 0 {
		limit = DefaultOutboundListLimit
	}
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+outboundWriteColumns+` FROM outbound_write_queue
		 WHERE status = ? ORDER BY created_at DESC LIMIT ?`, status, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	writes := []OutboundWrite{}
	for rows.Next() {
		w, err := scanOutboundWrite(rows)
		if err != nil {
			return nil, err
		}
		writes = append(writes, w)
	}
	return writes, rows.Err()
}

// Counts returns the number of writes in each status. A status with no rows is absent, so a
// caller that needs a complete set fills the gaps from its own list of statuses.
func (r *OutboundWriteRepository) Counts(ctx context.Context) (map[string]int64, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT status, COUNT(*) FROM outbound_write_queue GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	counts := map[string]int64{}
	for rows.Next() {
		var status string
		var n int64
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		counts[status] = n
	}
	return counts, rows.Err()
}

// DeadLetterSummary counts dead-lettered writes and reports the oldest.
func (r *OutboundWriteRepository) DeadLetterSummary(ctx context.Context) (count int64, oldestCreatedAt string, err error) {
	var oldest sql.NullInt64
	err = r.q.QueryRowContext(ctx,
		`SELECT COUNT(*), MIN(created_at) FROM outbound_write_queue WHERE status = ?`,
		OutboundDeadLetter).Scan(&count, &oldest)
	if oldest.Valid {
		oldestCreatedAt = EpochMsText(&oldest.Int64)
	}
	return count, oldestCreatedAt, err
}

// PruneSucceeded deletes succeeded writes created before the cutoff and returns how many went.
// The status is in the statement, not in a parameter: a dead-lettered write is the audit trail
// of a write that never reached its target, and age must never expire it. An in-flight or
// pending write is live work. Only a write the target has accepted is safe to forget.
func (r *OutboundWriteRepository) PruneSucceeded(ctx context.Context, before time.Time) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`DELETE FROM outbound_write_queue WHERE status = 'succeeded' AND created_at < ?`,
		EpochMs(before))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
