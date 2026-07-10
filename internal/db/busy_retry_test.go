package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestIsBusyErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"locked message", errors.New("database is locked (5) (SQLITE_BUSY)"), true},
		{"sqlite_busy token", errors.New("wrapped: SQLITE_BUSY"), true},
		{"wrapped locked", errors.New("retire skill: database is locked"), true},
		{"unrelated", errors.New("no such table: skills"), false},
		{"constraint", errors.New("UNIQUE constraint failed"), false},
	}
	for _, c := range cases {
		if got := isBusyErr(c.err); got != c.want {
			t.Errorf("%s: isBusyErr = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestRetryOnBusy_RetriesThenSucceeds proves a transient SQLITE_BUSY is retried
// (a peer released the WAL writer between attempts) and the write ultimately
// succeeds — the tail defense on top of busy_timeout for a direct writer.
func TestRetryOnBusy_RetriesThenSucceeds(t *testing.T) {
	attempts := 0
	res, err := retryOnBusy(context.Background(), func() (sql.Result, error) {
		attempts++
		if attempts < 3 {
			return nil, errors.New("database is locked (5) (SQLITE_BUSY)")
		}
		return driverResult{}, nil
	})
	if err != nil {
		t.Fatalf("expected success after retries, got %v", err)
	}
	if res == nil {
		t.Fatal("expected a non-nil result on success")
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3 (two busy retries then success)", attempts)
	}
}

// TestRetryOnBusy_BoundedGivesUp proves the retry is BOUNDED: a peer that never
// releases the writer eventually surfaces the busy error (fail-loud), so the
// caller's per-item resilience can record the item as failed and continue.
func TestRetryOnBusy_BoundedGivesUp(t *testing.T) {
	attempts := 0
	_, err := retryOnBusy(context.Background(), func() (sql.Result, error) {
		attempts++
		return nil, errors.New("database is locked (5) (SQLITE_BUSY)")
	})
	if err == nil {
		t.Fatal("expected the busy error to surface after bounded attempts")
	}
	if attempts != busyRetryMaxAttempts {
		t.Fatalf("attempts = %d, want busyRetryMaxAttempts=%d", attempts, busyRetryMaxAttempts)
	}
}

// TestRetryOnBusy_NonBusyReturnsImmediately proves a non-busy error is NOT
// retried — retrying a constraint/other failure would waste time and mask it.
func TestRetryOnBusy_NonBusyReturnsImmediately(t *testing.T) {
	attempts := 0
	_, err := retryOnBusy(context.Background(), func() (sql.Result, error) {
		attempts++
		return nil, errors.New("UNIQUE constraint failed")
	})
	if err == nil {
		t.Fatal("expected the non-busy error to surface")
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (non-busy errors are not retried)", attempts)
	}
}

// driverResult is a trivial sql.Result for the success case in tests.
type driverResult struct{}

func (driverResult) LastInsertId() (int64, error) { return 0, nil }
func (driverResult) RowsAffected() (int64, error) { return 1, nil }
