// busy_retry.go — the daemon-INDEPENDENT contention-tolerant write primitive.
//
// A standalone CLI writer (the mechanic apply, and the v1.6.0 per-item apply
// queue that reuses this) writes state.db DIRECTLY and must tolerate a peer — the
// running daemon — holding the single WAL writer. WAL already allows concurrent
// readers plus one writer, and Open sets busy_timeout=30s so a blocked writer
// WAITS its turn rather than failing immediately (verified: a peer holding the
// writer 2s makes the next write wait ~2s then succeed). This adds a BOUNDED
// retry-with-backoff for the rare residual case where a peer holds the writer
// LONGER than one 30s busy_timeout window (a heavy daemon maintenance/consolidation
// pass). It is a tail defense on top of busy_timeout, never a substitute for it.
//
// The invariant this serves: the mechanic must never fail because no daemon is
// running (then there is no contention at all), and never fail with SQLITE_BUSY
// because one is (busy_timeout + this retry absorb the wait). The daemon is never
// a dependency — routing writes through it is explicitly NOT the mechanism.
package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	sqlite "modernc.org/sqlite"
)

// sqliteBusyPrimaryCode is SQLite's primary result code for a busy/locked database
// (SQLITE_BUSY). The extended busy codes (SQLITE_BUSY_SNAPSHOT/_RECOVERY/_TIMEOUT)
// share this low byte, so masking to the primary code catches them all.
const sqliteBusyPrimaryCode = 5

const (
	// busyRetryMaxAttempts bounds the retry: each ExecContext already waits up to
	// busy_timeout (30s) for the WAL writer, so this adds a few extra windows for a
	// genuine >30s peer hold, then surfaces the busy error (fail-loud) so a caller's
	// per-item resilience can record the item as failed and continue.
	busyRetryMaxAttempts = 3
	// busyRetryBaseBackoff is the first inter-attempt pause; it doubles each retry.
	busyRetryBaseBackoff = 200 * time.Millisecond
)

// isBusyErr reports whether err is a SQLITE_BUSY / "database is locked" contention
// failure — the recoverable error a peer writer produces when it holds the WAL
// writer past our busy_timeout. Other errors (constraint, no-such-table) are NOT
// busy and must not be retried.
func isBusyErr(err error) bool {
	if err == nil {
		return false
	}
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code()&0xFF == sqliteBusyPrimaryCode {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "sqlite_busy")
}

// retryOnBusy runs exec, retrying with exponential backoff ONLY on a busy error,
// bounded by busyRetryMaxAttempts. A non-busy error returns immediately; context
// cancellation during a backoff returns the context error. Extracted from
// ExecContextRetry so the retry policy is unit-testable without real contention.
func retryOnBusy(ctx context.Context, exec func() (sql.Result, error)) (sql.Result, error) {
	backoff := busyRetryBaseBackoff
	var lastErr error
	for attempt := 0; attempt < busyRetryMaxAttempts; attempt++ {
		res, err := exec()
		if err == nil {
			return res, nil
		}
		if !isBusyErr(err) {
			return nil, err
		}
		lastErr = err
		if attempt == busyRetryMaxAttempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
	}
	return nil, lastErr
}

// ExecContextRetry is ExecContext with a bounded retry-with-backoff on
// SQLITE_BUSY. It is the daemon-independent write path a standalone CLI writer
// uses: it writes directly and simply waits its turn for the WAL writer, working
// whether or not a daemon is running and never requiring one.
func (s *Store) ExecContextRetry(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return retryOnBusy(ctx, func() (sql.Result, error) {
		return s.ExecContext(ctx, query, args...)
	})
}
