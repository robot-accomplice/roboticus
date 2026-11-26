package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const migration196 = "196_approval_times_epoch_ms.sql"

// TestMigration196_ApprovalTimesBecomeEpochMs pins the rebuild that moves the four
// approval_requests time columns from TEXT to INTEGER epoch ms (KOP-434 phase 2).
//
// WHY THIS MATTERS: each column carries a safety decision, so each must fail toward the safe side.
//   - timeout_at decides when a pending request dies. An unreadable value must expire on the next
//     sweep. It must never extend the request.
//   - resumed_at is the claim that stops a second resume. A non-NULL value that does not parse must
//     stay non-NULL, or an approved tool runs again.
//   - decided_at must stay non-NULL on a decided row.
//   - created_at ages the row for retention. An unreadable value keeps a full window.
//
// NULL must stay NULL in the two nullable columns: a NULL resumed_at is how the reconciler finds
// approved work that still waits for its resume.
func TestMigration196_ApprovalTimesBecomeEpochMs(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Put the table back in its pre-196 shape: every time column TEXT.
	for _, stmt := range []string{
		`DROP TABLE approval_requests`,
		`CREATE TABLE approval_requests (
		    id TEXT PRIMARY KEY,
		    tool_name TEXT NOT NULL,
		    tool_input TEXT NOT NULL,
		    session_id TEXT,
		    turn_id TEXT,
		    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'approved', 'denied', 'timed_out')),
		    decided_by TEXT,
		    decided_at TEXT,
		    timeout_at TEXT NOT NULL,
		    created_at TEXT NOT NULL DEFAULT (datetime('now')),
		    requester_sender_id TEXT,
		    requester_platform TEXT,
		    resumed_at TEXT,
		    resume_error TEXT,
		    matched_rule TEXT)`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	sqliteText, rfc := want.Format(dbTimeLayout), want.Format(time.RFC3339)
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	for _, r := range []struct {
		id, status                         string
		decided, timeout, created, resumed any
	}{
		{"sqlite-text", "approved", sqliteText, rfc, sqliteText, sqliteText},
		{"rfc3339-text", "approved", rfc, rfc, rfc, rfc},
		{"unparseable", "approved", "x", "x", "x", "x"},
		{"pending-bad-timeout", "pending", nil, "x", sqliteText, nil},
		{"pending-live", "pending", nil, future, sqliteText, nil},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO approval_requests (id, tool_name, tool_input, status, decided_at, timeout_at, created_at, resumed_at, matched_rule)
			 VALUES (?, 'bash', '{}', ?, ?, ?, ?, ?, 'rule-1')`,
			r.id, r.status, r.decided, r.timeout, r.created, r.resumed); err != nil {
			t.Fatalf("seed %s: %v", r.id, err)
		}
	}

	sqlText, err := migrationsFS.ReadFile("migrations/" + migration196)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	before := EpochMs(time.Now())
	if err := store.applyMigration(migration196, 1_000_196, string(sqlText)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	after := EpochMs(time.Now())

	type times struct {
		types            string
		decided, resumed sql.NullInt64
		timeout, created int64
		matchedRule      string
	}
	read := func(id string) (r times) {
		t.Helper()
		if err := store.QueryRowContext(ctx,
			`SELECT typeof(decided_at)||','||typeof(timeout_at)||','||typeof(created_at)||','||typeof(resumed_at),
			        decided_at, timeout_at, created_at, resumed_at, COALESCE(matched_rule, '')
			 FROM approval_requests WHERE id = ?`, id,
		).Scan(&r.types, &r.decided, &r.timeout, &r.created, &r.resumed, &r.matchedRule); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return
	}
	inMigrationWindow := func(ms int64) bool { return ms >= before && ms <= after }

	for _, id := range []string{"sqlite-text", "rfc3339-text"} {
		r := read(id)
		w := EpochMs(want)
		if r.types != "integer,integer,integer,integer" ||
			r.decided.Int64 != w || r.timeout != w || r.created != w || r.resumed.Int64 != w {
			t.Errorf("%s: got %+v, want every time integer %d", id, r, w)
		}
		if r.matchedRule != "rule-1" {
			t.Errorf("%s: matched_rule = %q, want rule-1 (other columns must copy unchanged)", id, r.matchedRule)
		}
	}

	bad := read("unparseable")
	if bad.types != "integer,integer,integer,integer" {
		t.Errorf("unparseable: types %s, want all integer", bad.types)
	}
	if !bad.resumed.Valid || !inMigrationWindow(bad.resumed.Int64) {
		t.Errorf("unparseable resumed_at = %+v: must stay non-NULL, or the approved tool runs again", bad.resumed)
	}
	if !bad.decided.Valid || !inMigrationWindow(bad.decided.Int64) {
		t.Errorf("unparseable decided_at = %+v: a decided row must stay decided", bad.decided)
	}
	if !inMigrationWindow(bad.timeout) {
		t.Errorf("unparseable timeout_at = %d: must be the migration time, never later", bad.timeout)
	}
	if !inMigrationWindow(bad.created) {
		t.Errorf("unparseable created_at = %d: must be the migration time (a full retention window)", bad.created)
	}

	if r := read("pending-live"); r.decided.Valid || r.resumed.Valid {
		t.Errorf("pending-live: decided_at %+v resumed_at %+v, want NULL kept NULL", r.decided, r.resumed)
	}

	// The default must still fill created_at, now as epoch ms.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO approval_requests (id, tool_name, tool_input, timeout_at) VALUES ('fresh', 'bash', '{}', ?)`,
		after); err != nil {
		t.Fatal(err)
	}
	if r := read("fresh"); r.created < before {
		t.Errorf("fresh: created_at = %d, want integer default >= %d", r.created, before)
	}

	var idx int
	if err := store.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_approvals_status'`,
	).Scan(&idx); err != nil || idx != 1 {
		t.Errorf("idx_approvals_status missing after rebuild (count %d, err %v)", idx, err)
	}

	// The sweep must expire the unreadable timeout and keep the live one. The migration stamped the
	// unreadable timeout with the current millisecond and the sweep compares with a strict "<" on the
	// wall clock, so poll until the clock passes that millisecond.
	approvals := NewApprovalsRepository(store)
	require.Eventually(t, func() bool {
		n, err := approvals.ExpireOverduePending(ctx)
		return err == nil && n > 0
	}, 10*time.Second, time.Millisecond)
	for id, wantStatus := range map[string]string{"pending-bad-timeout": "timed_out", "pending-live": "pending"} {
		var got string
		if err := store.QueryRowContext(ctx, `SELECT status FROM approval_requests WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != wantStatus {
			t.Errorf("%s: status %q after sweep, want %q", id, got, wantStatus)
		}
	}
}
