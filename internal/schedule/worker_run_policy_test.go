package schedule

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

// policyWorker returns a worker whose clock the test sets, and a pointer to the run counter.
func policyWorker(t *testing.T, now *time.Time, run func(*CronJob) error) *CronWorker {
	t.Helper()
	w := NewCronWorker(testutil.TempStore(t), "inst", time.Second,
		CronExecutorFunc(func(_ context.Context, j *CronJob) error { return run(j) }), nil)
	w.now = func() time.Time { return *now }
	return w
}

func insertPolicyJob(t *testing.T, w *CronWorker, id, kind, expr string, everyMs int64, nextRun *time.Time, lateWindowMs int64, activeHours string) {
	t.Helper()
	var next any
	if nextRun != nil {
		next = nextRun.UnixMilli()
	}
	if _, err := w.store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, next_run_at, late_window_ms, active_hours)
		 VALUES (?, ?, 'a1', ?, ?, ?, '{}', 1, ?, ?, ?)`,
		id, "job-"+id, kind, expr, everyMs, next, lateWindowMs, activeHours); err != nil {
		t.Fatal(err)
	}
}

type runRow struct{ status, reason string }

func runRows(t *testing.T, w *CronWorker, id string) []runRow {
	t.Helper()
	rows, err := w.store.QueryContext(context.Background(),
		`SELECT status, COALESCE(reason, '') FROM cron_runs WHERE job_id = ? ORDER BY timestamp`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []runRow
	for rows.Next() {
		var r runRow
		if err := rows.Scan(&r.status, &r.reason); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func jobState(t *testing.T, w *CronWorker, id string) (enabled bool, nextRun sql.NullString, lastStatus sql.NullString) {
	t.Helper()
	var nextMs sql.NullInt64
	if err := w.store.QueryRowContext(context.Background(),
		`SELECT enabled, next_run_at, last_status FROM cron_jobs WHERE id = ?`, id).Scan(&enabled, &nextMs, &lastStatus); err != nil {
		t.Fatal(err)
	}
	// Render epoch ms as RFC3339 UTC so assertions read as wall-clock times.
	if nextMs.Valid {
		nextRun = sql.NullString{String: time.UnixMilli(nextMs.Int64).UTC().Format(time.RFC3339), Valid: true}
	}
	return
}

// EA-R20, end to end: the daemon was down from before 08:00 until 15:00. The 08:00 briefing must
// not go out at 15:00. The skip is recorded with its reason, the job stays enabled, and tomorrow's
// 08:00 is the next run, so one outage costs one briefing, not every briefing after it.
func TestTick_MissedBriefingBeyondLateWindowIsSkippedAndRecorded(t *testing.T) {
	now := time.Date(2026, 11, 16, 15, 0, 0, 0, time.UTC)
	ran := 0
	w := policyWorker(t, &now, func(*CronJob) error { ran++; return nil })
	scheduled := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	insertPolicyJob(t, w, "brief", "cron", "0 8 * * *", 0, &scheduled, (30 * time.Minute).Milliseconds(), "")

	w.tick(context.Background())

	if ran != 0 {
		t.Fatal("a briefing 7h late beyond a 30m window was sent")
	}
	runs := runRows(t, w, "brief")
	if len(runs) != 1 || runs[0].status != string(CronRunSkippedMissed) || runs[0].reason == "" {
		t.Fatalf("skip not recorded with a reason: %+v", runs)
	}
	enabled, next, last := jobState(t, w, "brief")
	if !enabled {
		t.Fatal("a skipped recurring job was disabled")
	}
	if next.String != "2026-11-17T08:00:00Z" {
		t.Fatalf("next_run_at = %q, want tomorrow 08:00", next.String)
	}
	if last.String != string(CronRunSkippedMissed) {
		t.Fatalf("last_status = %q, want %q", last.String, CronRunSkippedMissed)
	}
}

// The same outage, but the daemon is back at 08:10: the briefing is late inside the window and
// must still go out.
func TestTick_LateBriefingInsideWindowStillRuns(t *testing.T) {
	now := time.Date(2026, 11, 16, 8, 10, 0, 0, time.UTC)
	ran := 0
	w := policyWorker(t, &now, func(*CronJob) error { ran++; return nil })
	scheduled := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	insertPolicyJob(t, w, "brief", "cron", "0 8 * * *", 0, &scheduled, (30 * time.Minute).Milliseconds(), "")

	w.tick(context.Background())
	if ran != 1 {
		t.Fatalf("a briefing 10m late inside a 30m window did not run (ran=%d)", ran)
	}
}

// A missed one-shot is over: skipping it must also disable it, or it would be "due" on every tick
// and record a skip every tick forever.
func TestTick_MissedOneShotIsSkippedOnceAndDisabled(t *testing.T) {
	now := time.Date(2026, 11, 16, 15, 0, 0, 0, time.UTC)
	ran := 0
	w := policyWorker(t, &now, func(*CronJob) error { ran++; return nil })
	insertPolicyJob(t, w, "once", "at", "2026-11-16T08:00:00Z", 0, nil, (time.Hour).Milliseconds(), "")

	w.tick(context.Background())
	now = now.Add(time.Minute)
	w.tick(context.Background())

	if ran != 0 {
		t.Fatal("a missed one-shot ran")
	}
	if runs := runRows(t, w, "once"); len(runs) != 1 {
		t.Fatalf("want exactly one skip record, got %+v", runs)
	}
	if enabled, _, _ := jobState(t, w, "once"); enabled {
		t.Fatal("a skipped one-shot stayed enabled")
	}
}

// Section 5.1: the inbox check runs every 15 minutes inside active hours only. At 23:00 it does
// not run and it sleeps until 08:00. One deferral is recorded for the whole closed period, not one
// per tick, so the run history stays readable.
func TestTick_IntervalCheckOutsideActiveHoursDefersToOpening(t *testing.T) {
	now := time.Date(2026, 11, 16, 23, 0, 0, 0, time.UTC)
	ran := 0
	w := policyWorker(t, &now, func(*CronJob) error { ran++; return nil })
	insertPolicyJob(t, w, "inbox", "interval", "", (15 * time.Minute).Milliseconds(), nil, 0, "TZ=UTC 08:00-18:00")

	w.tick(context.Background())
	now = now.Add(15 * time.Minute)
	w.tick(context.Background())

	if ran != 0 {
		t.Fatal("a check ran outside active hours")
	}
	runs := runRows(t, w, "inbox")
	if len(runs) != 1 || runs[0].status != string(CronRunDeferredInactive) {
		t.Fatalf("want one deferral record, got %+v", runs)
	}
	if _, next, _ := jobState(t, w, "inbox"); next.String != "2026-11-17T08:00:00Z" {
		t.Fatalf("next_run_at = %q, want the 08:00 opening", next.String)
	}

	now = time.Date(2026, 11, 17, 8, 0, 30, 0, time.UTC)
	w.tick(context.Background())
	if ran != 1 {
		t.Fatalf("the check did not run at the opening (ran=%d)", ran)
	}
}

// EA-R22: a silent check that found nothing records a quiet run. It is a success: it must not
// count as a failure, schedule a retry, or open the circuit breaker.
func TestTick_QuietRunIsRecordedAsQuietSuccess(t *testing.T) {
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	w := policyWorker(t, &now, func(*CronJob) error { return ErrQuietRun })
	insertPolicyJob(t, w, "inbox", "interval", "", (15 * time.Minute).Milliseconds(), nil, 0, "")

	w.tick(context.Background())

	runs := runRows(t, w, "inbox")
	if len(runs) != 1 || runs[0].status != string(CronRunQuiet) {
		t.Fatalf("want one quiet run, got %+v", runs)
	}
	var retries, consecutive int
	if err := w.store.QueryRowContext(context.Background(),
		`SELECT retry_count, consecutive_errors FROM cron_jobs WHERE id = 'inbox'`).Scan(&retries, &consecutive); err != nil {
		t.Fatal(err)
	}
	if retries != 0 || consecutive != 0 {
		t.Fatalf("a quiet run counted as a failure: retry_count=%d consecutive_errors=%d", retries, consecutive)
	}
	if _, next, _ := jobState(t, w, "inbox"); next.String != "2026-11-16T09:15:00Z" {
		t.Fatalf("next_run_at = %q, want the regular next interval", next.String)
	}
}

// An operator who presses "run now" has decided to run the job now. RunJobNow ignores the late
// window and active hours; it still reports a quiet run as success.
func TestRunJobNow_IgnoresRunPolicyAndAcceptsQuiet(t *testing.T) {
	now := time.Date(2026, 11, 16, 23, 0, 0, 0, time.UTC)
	ran := 0
	w := policyWorker(t, &now, func(*CronJob) error { ran++; return ErrQuietRun })
	scheduled := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	insertPolicyJob(t, w, "inbox", "interval", "", (15 * time.Minute).Milliseconds(), &scheduled, (time.Minute).Milliseconds(), "TZ=UTC 08:00-18:00")

	if err := w.RunJobNow(context.Background(), "inbox"); err != nil {
		t.Fatalf("RunJobNow returned %v for a quiet run", err)
	}
	if ran != 1 {
		t.Fatal("RunJobNow did not run the job")
	}
}

// A run whose job was disabled while it ran is recorded as stopped. It is not a failure: it must
// not retry (a retry would run the job the user just stopped) or open the circuit breaker.
func TestTick_StoppedRunIsRecordedAndNotRetried(t *testing.T) {
	now := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	w := policyWorker(t, &now, func(*CronJob) error { return ErrJobStopped })
	insertPolicyJob(t, w, "inbox", "interval", "", (15 * time.Minute).Milliseconds(), nil, 0, "")

	w.tick(context.Background())

	runs := runRows(t, w, "inbox")
	if len(runs) != 1 || runs[0].status != string(CronRunStopped) {
		t.Fatalf("want one stopped run, got %+v", runs)
	}
	var retries, consecutive int
	if err := w.store.QueryRowContext(context.Background(),
		`SELECT retry_count, consecutive_errors FROM cron_jobs WHERE id = 'inbox'`).Scan(&retries, &consecutive); err != nil {
		t.Fatal(err)
	}
	if retries != 0 || consecutive != 0 {
		t.Fatalf("a stopped run counted as a failure: retry_count=%d consecutive_errors=%d", retries, consecutive)
	}
}
