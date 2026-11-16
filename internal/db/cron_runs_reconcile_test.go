package db

import (
	"context"
	"testing"
)

// Legacy installs created cron_runs with (error, created_at); the canonical
// schema uses (error_msg, timestamp). The read path was patched to tolerate both
// (c6136454), but CronWorker.recordRun writes the canonical names — so once the
// starved scheduler revives, every run-history insert fails on a legacy table.
// reconcileCronRunsColumns must converge legacy -> canonical idempotently so the
// dual-read band-aid can be removed.
func TestReconcileCronRunsColumns_ConvergesLegacyToCanonical(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Rebuild cron_runs in the legacy shape and seed one historical row.
	for _, stmt := range []string{
		`DROP TABLE cron_runs`,
		`CREATE TABLE cron_runs (
			id TEXT PRIMARY KEY,
			job_id TEXT NOT NULL,
			status TEXT NOT NULL,
			duration_ms INTEGER,
			error TEXT,
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			output_text TEXT
		)`,
		`INSERT INTO cron_runs (id, job_id, status, duration_ms, error, created_at, output_text)
		 VALUES ('r1', 'j1', 'failed', 12, 'boom', '2026-04-06T11:30:49Z', 'out')`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed legacy cron_runs (%q): %v", stmt, err)
		}
	}

	if err := store.reconcileCronRunsColumns(); err != nil {
		t.Fatalf("reconcileCronRunsColumns: %v", err)
	}

	// Canonical columns present, legacy columns gone.
	for col, want := range map[string]bool{"error_msg": true, "timestamp": true, "error": false, "created_at": false} {
		got, err := store.columnExists("cron_runs", col)
		if err != nil {
			t.Fatalf("columnExists %s: %v", col, err)
		}
		if got != want {
			t.Fatalf("cron_runs column %q exists=%v, want %v", col, got, want)
		}
	}

	// Historical data is preserved under the renamed columns.
	var errMsg, ts string
	if err := store.QueryRowContext(ctx,
		`SELECT error_msg, timestamp FROM cron_runs WHERE id='r1'`).Scan(&errMsg, &ts); err != nil {
		t.Fatalf("read converged row: %v", err)
	}
	if errMsg != "boom" || ts != "2026-04-06T11:30:49Z" {
		t.Fatalf("converged row = (%q, %q), want (boom, 2026-04-06T11:30:49Z)", errMsg, ts)
	}

	// A canonical recordRun-style insert now succeeds against the converged table.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_runs (job_id, status, duration_ms, error_msg, timestamp)
		 VALUES ('j1', 'success', 5, '', '2026-06-11T19:00:00Z')`); err != nil {
		t.Fatalf("canonical insert after convergence: %v", err)
	}

	// Idempotent: a second pass on the already-canonical table is a no-op.
	if err := store.reconcileCronRunsColumns(); err != nil {
		t.Fatalf("second reconcile pass: %v", err)
	}
}

// output_text exists only on legacy cron_runs; the canonical CREATE TABLE omits
// it, and the dual-read's canonical branch returned a bare ” for it (lossy).
// Canonicalize output_text across all installs and read it through the single
// canonical query so captured cron output survives uniformly and the legacy
// read fallback can be retired.
func TestListCronRuns_ReadsOutputTextOnFreshInstall(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, payload_json, enabled)
		 VALUES ('j1', 'briefing', 'a1', 'cron', '0 8 * * *', '{}', 1)`); err != nil {
		t.Fatalf("seed parent cron_job: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_runs (job_id, status, duration_ms, error_msg, output_text, timestamp)
		 VALUES ('j1', 'success', 5, '', 'captured output', '2026-06-11T19:00:00Z')`); err != nil {
		t.Fatalf("insert canonical row with output_text on fresh install: %v", err)
	}

	rows, err := NewRouteQueries(store).ListCronRuns(ctx, 10)
	if err != nil {
		t.Fatalf("ListCronRuns: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var got string
	for rows.Next() {
		var id, jobID, status, errMsg, output, ts string
		var dur int64
		var reason *string
		if err := rows.Scan(&id, &jobID, &status, &dur, &errMsg, &output, &ts, &reason); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = output
	}
	if got != "captured output" {
		t.Fatalf("output_text = %q, want 'captured output' (canonicalized + read canonically)", got)
	}
}
