package db

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

const migration197 = "197_cron_times_epoch_ms.sql"

// TestMigration197_CronTimesBecomeEpochMs pins the change that moves the four cron time columns
// from TEXT to INTEGER epoch ms (KOP-434 phase 2).
//
// WHY THIS MATTERS: each column fails toward a different safe side.
//   - lease_expires_at is a 60 s mutex. An unreadable value must read as expired, or the job is
//     locked out until a human clears the lease.
//   - next_run_at decides when the job fires. An unreadable value must make the job due now, never
//     never.
//   - last_run_at must stay non-NULL, so the job still reads as run.
//   - cron_runs.timestamp ages the row for retention. An unreadable value keeps a full window.
//
// NULL must stay NULL: a NULL next_run_at is an unscheduled job, and a NULL lease is a free job.
// cron_runs.job_id is a foreign key into cron_jobs, so the FK must still hold after the change.
func TestMigration197_CronTimesBecomeEpochMs(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Put both tables back in their pre-197 shape: every time column TEXT.
	for _, stmt := range []string{
		`DROP TABLE cron_runs`,
		`DROP TABLE cron_jobs`,
		`CREATE TABLE cron_jobs (
		    id TEXT PRIMARY KEY,
		    name TEXT NOT NULL,
		    enabled INTEGER NOT NULL DEFAULT 1,
		    schedule_kind TEXT NOT NULL,
		    agent_id TEXT NOT NULL,
		    payload_json TEXT NOT NULL,
		    last_run_at TEXT,
		    next_run_at TEXT,
		    lease_holder TEXT,
		    lease_expires_at TEXT)`,
		`CREATE INDEX idx_cron_jobs_next_run ON cron_jobs(next_run_at) WHERE enabled = 1`,
		`CREATE INDEX idx_cron_jobs_enabled ON cron_jobs(enabled, next_run_at)`,
		`CREATE TABLE cron_runs (
		    id TEXT PRIMARY KEY DEFAULT (hex(randomblob(16))),
		    job_id TEXT NOT NULL REFERENCES cron_jobs(id),
		    status TEXT NOT NULL,
		    duration_ms INTEGER DEFAULT 0,
		    error_msg TEXT DEFAULT '',
		    timestamp TEXT NOT NULL DEFAULT (datetime('now')),
		    output_text TEXT,
		    reason TEXT)`,
		`CREATE INDEX idx_cron_runs_job ON cron_runs(job_id, timestamp)`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	sqliteText, rfc := want.Format(dbTimeLayout), want.Format(time.RFC3339)
	for _, j := range []struct {
		id                    string
		lastRun, next, leaseX any
	}{
		{"sqlite-text", sqliteText, sqliteText, sqliteText},
		{"rfc3339-text", rfc, rfc, rfc},
		{"unparseable", "x", "x", "x"},
		{"never-run", nil, nil, nil},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO cron_jobs (id, name, schedule_kind, agent_id, payload_json, last_run_at, next_run_at, lease_holder, lease_expires_at)
			 VALUES (?, ?, 'every', 'a1', '{}', ?, ?, 'w1', ?)`,
			j.id, j.id, j.lastRun, j.next, j.leaseX); err != nil {
			t.Fatalf("seed job %s: %v", j.id, err)
		}
	}
	for id, ts := range map[string]string{"run-sqlite": sqliteText, "run-rfc": rfc, "run-bad": "x"} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO cron_runs (id, job_id, status, timestamp, output_text, reason) VALUES (?, 'sqlite-text', 'ok', ?, 'out', 'why')`,
			id, ts); err != nil {
			t.Fatalf("seed run %s: %v", id, err)
		}
	}

	sqlText, err := migrationsFS.ReadFile("migrations/" + migration197)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	before := EpochMs(time.Now())
	if err := store.applyMigration(migration197, 1_000_197, string(sqlText)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	after := EpochMs(time.Now())
	inMigrationWindow := func(ms int64) bool { return ms >= before && ms <= after }

	type job struct {
		types                string
		lastRun, next, lease sql.NullInt64
	}
	readJob := func(id string) (r job) {
		t.Helper()
		if err := store.QueryRowContext(ctx,
			`SELECT typeof(last_run_at)||','||typeof(next_run_at)||','||typeof(lease_expires_at),
			        last_run_at, next_run_at, lease_expires_at
			 FROM cron_jobs WHERE id = ?`, id,
		).Scan(&r.types, &r.lastRun, &r.next, &r.lease); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return
	}
	w := EpochMs(want)
	for _, id := range []string{"sqlite-text", "rfc3339-text"} {
		if r := readJob(id); r.types != "integer,integer,integer" ||
			r.lastRun.Int64 != w || r.next.Int64 != w || r.lease.Int64 != w {
			t.Errorf("%s: got %+v, want every time integer %d", id, r, w)
		}
	}
	bad := readJob("unparseable")
	if !bad.lastRun.Valid || !inMigrationWindow(bad.lastRun.Int64) {
		t.Errorf("unparseable last_run_at = %+v: must stay non-NULL at the migration time", bad.lastRun)
	}
	if !bad.next.Valid || !inMigrationWindow(bad.next.Int64) {
		t.Errorf("unparseable next_run_at = %+v: must be due now, never never", bad.next)
	}
	if !bad.lease.Valid || !inMigrationWindow(bad.lease.Int64) {
		t.Errorf("unparseable lease_expires_at = %+v: must expire at the migration time", bad.lease)
	}
	if r := readJob("never-run"); r.types != "null,null,null" {
		t.Errorf("never-run: types %s, want NULL kept NULL", r.types)
	}

	readRun := func(id string) (typ string, ts int64, out, reason string) {
		t.Helper()
		if err := store.QueryRowContext(ctx,
			`SELECT typeof(timestamp), timestamp, COALESCE(output_text, ''), COALESCE(reason, '') FROM cron_runs WHERE id = ?`, id,
		).Scan(&typ, &ts, &out, &reason); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return
	}
	for _, id := range []string{"run-sqlite", "run-rfc"} {
		if typ, ts, out, reason := readRun(id); typ != "integer" || ts != w || out != "out" || reason != "why" {
			t.Errorf("%s: got %s %d %q %q, want integer %d and other columns copied", id, typ, ts, out, reason, w)
		}
	}
	if typ, ts, _, _ := readRun("run-bad"); typ != "integer" || !inMigrationWindow(ts) {
		t.Errorf("run-bad: timestamp %s %d, want the migration time (a full retention window)", typ, ts)
	}

	// The default must still fill timestamp, now as epoch ms.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_runs (id, job_id, status) VALUES ('fresh', 'never-run', 'ok')`); err != nil {
		t.Fatal(err)
	}
	if typ, ts, _, _ := readRun("fresh"); typ != "integer" || ts < before {
		t.Errorf("fresh: timestamp %s %d, want integer default >= %d", typ, ts, before)
	}

	// The rebuilt child must still enforce its foreign key.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_runs (id, job_id, status) VALUES ('orphan', 'no-such-job', 'ok')`); err == nil {
		t.Error("cron_runs accepted a row for a missing job: the foreign key is lost")
	}

	for _, name := range []string{"idx_cron_jobs_next_run", "idx_cron_jobs_enabled", "idx_cron_runs_job"} {
		var n int
		if err := store.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name,
		).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s missing after migration (count %d, err %v)", name, n, err)
		}
	}

	// The sweep must free the unreadable lease and keep the future-dated one. The sweep
	// runs one millisecond after now, because it compares with "<" and the migration
	// stamped the unreadable lease with the current millisecond.
	if _, err := store.ExecContext(ctx,
		`UPDATE cron_jobs SET lease_expires_at = ? WHERE id = 'rfc3339-text'`, EpochMs(time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, err := ClearExpiredCronLeases(ctx, store, time.Now().Add(time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	for id, wantHeld := range map[string]bool{"unparseable": false, "rfc3339-text": true} {
		var holder sql.NullString
		if err := store.QueryRowContext(ctx, `SELECT lease_holder FROM cron_jobs WHERE id = ?`, id).Scan(&holder); err != nil {
			t.Fatal(err)
		}
		if holder.Valid != wantHeld {
			t.Errorf("%s: lease held = %v after sweep, want %v", id, holder.Valid, wantHeld)
		}
	}
}
