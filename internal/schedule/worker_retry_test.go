package schedule

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

func TestCronWorker_RetryIncrementsOnFailure(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Insert a job.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, retry_count, max_retries, retry_delay_ms)
		 VALUES ('j1', 'test-job', 'a1', 'interval', '', 60000, '{}', 1, 0, 3, 1000)`)

	failExec := CronExecutorFunc(func(ctx context.Context, job *CronJob) error {
		return errors.New("simulated failure")
	})

	worker := NewCronWorker(store, "test-instance", time.Minute, failExec, nil)
	worker.tick(ctx)

	// Check retry count was incremented.
	var retryCount int
	row := store.QueryRowContext(ctx, `SELECT retry_count FROM cron_jobs WHERE id = 'j1'`)
	if err := row.Scan(&retryCount); err != nil {
		t.Fatalf("scan retry_count: %v", err)
	}
	if retryCount != 1 {
		t.Errorf("retry_count = %d, want 1", retryCount)
	}
}

func TestCronWorker_RetryResetsOnSuccess(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Insert a job with retry_count=2 (was failing).
	_, _ = store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, retry_count, max_retries, retry_delay_ms)
		 VALUES ('j2', 'test-job', 'a1', 'interval', '', 60000, '{}', 1, 2, 3, 1000)`)

	successExec := CronExecutorFunc(func(ctx context.Context, job *CronJob) error {
		return nil
	})

	worker := NewCronWorker(store, "test-instance", time.Minute, successExec, nil)
	worker.tick(ctx)

	var retryCount int
	row := store.QueryRowContext(ctx, `SELECT retry_count FROM cron_jobs WHERE id = 'j2'`)
	if err := row.Scan(&retryCount); err != nil {
		t.Fatalf("scan retry_count: %v", err)
	}
	if retryCount != 0 {
		t.Errorf("retry_count = %d, want 0 after success", retryCount)
	}
}

func TestCronWorker_RetryExhaustion(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Insert a job at max retries.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, retry_count, max_retries, retry_delay_ms)
		 VALUES ('j3', 'test-job', 'a1', 'interval', '', 60000, '{}', 1, 3, 3, 1000)`)

	failExec := CronExecutorFunc(func(ctx context.Context, job *CronJob) error {
		return errors.New("persistent failure")
	})

	worker := NewCronWorker(store, "test-instance", time.Minute, failExec, nil)
	worker.tick(ctx)

	// After exhaustion, retry_count should be reset to 0.
	var retryCount int
	row := store.QueryRowContext(ctx, `SELECT retry_count FROM cron_jobs WHERE id = 'j3'`)
	if err := row.Scan(&retryCount); err != nil {
		t.Fatalf("scan retry_count: %v", err)
	}
	if retryCount != 0 {
		t.Errorf("retry_count = %d, want 0 after exhaustion reset", retryCount)
	}

	// Should have an "exhausted" run recorded.
	var exhaustedCount int
	row = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM cron_runs WHERE job_id = 'j3' AND status = 'exhausted'`)
	if err := row.Scan(&exhaustedCount); err != nil {
		t.Fatalf("scan exhausted count: %v", err)
	}
	if exhaustedCount != 1 {
		t.Errorf("exhausted runs = %d, want 1", exhaustedCount)
	}
}

// THE DEFECT (KOP-100 (#334)), as a test. A cron retry re-runs the ENTIRE agentic turn, and the ReAct loop can
// send an email and THEN fail on a later step -- a guard trip, a provider error, a context overflow.
// Every non-nil error was treated as retryable, so a job that sent a mail and then tripped a guard
// sent that mail up to four times.
//
// The counter is the assertion, not a log line: retry_count must stay at zero, because a bumped
// counter is precisely what schedules the replay.
func TestCronWorker_SideEffectCommittedIsNotRetried(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, _ = store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, retry_count, max_retries, retry_delay_ms)
		 VALUES ('se1', 'digest-job', 'a1', 'interval', '', 60000, '{}', 1, 0, 3, 1000)`)

	sentThenFailed := CronExecutorFunc(func(ctx context.Context, job *CronJob) error {
		return fmt.Errorf("%w (send_email): guard tripped after the mail went out", ErrSideEffectCommitted)
	})

	worker := NewCronWorker(store, "test-instance", time.Minute, sentThenFailed, nil)
	worker.tick(ctx)

	var retryCount int
	if err := store.QueryRowContext(ctx, `SELECT retry_count FROM cron_jobs WHERE id = 'se1'`).Scan(&retryCount); err != nil {
		t.Fatalf("scan retry_count: %v", err)
	}
	if retryCount != 0 {
		t.Errorf("retry_count = %d, want 0: the attempt already sent the mail, so scheduling a replay sends it again", retryCount)
	}

	var status string
	if err := store.QueryRowContext(ctx,
		`SELECT status FROM cron_runs WHERE job_id = 'se1' ORDER BY rowid DESC LIMIT 1`).Scan(&status); err != nil {
		t.Fatalf("scan run status: %v", err)
	}
	if status != string(CronRunDeadLettered) {
		t.Errorf("run status = %q, want %q: the operator needs to distinguish \"nothing happened, we will retry\" from \"something happened, so we stopped\"",
			status, CronRunDeadLettered)
	}
}

// The job must stay ENABLED. A daily digest that failed after sending one mail must not be retried
// today and must still run tomorrow; disabling it would turn one bad run into a silent outage the
// operator discovers days later. At-most-once is a guarantee about the RUN, not about the job.
func TestCronWorker_DeadLetteredJobStaysEnabledForItsNextSchedule(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, _ = store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, retry_count, max_retries, retry_delay_ms)
		 VALUES ('se2', 'digest-job', 'a1', 'interval', '', 60000, '{}', 1, 0, 3, 1000)`)

	worker := NewCronWorker(store, "test-instance", time.Minute,
		CronExecutorFunc(func(ctx context.Context, job *CronJob) error {
			return fmt.Errorf("%w (send_message): failed after delivery", ErrSideEffectCommitted)
		}), nil)
	worker.tick(ctx)

	var enabled int
	if err := store.QueryRowContext(ctx, `SELECT enabled FROM cron_jobs WHERE id = 'se2'`).Scan(&enabled); err != nil {
		t.Fatalf("scan enabled: %v", err)
	}
	if enabled != 1 {
		t.Error("a dead-lettered run must not disable the job: tomorrow's digest still has to run")
	}
}

// The other half of the contract, and the reason this is a distinction rather than a blanket
// no-retry: a failure that committed NOTHING is still worth retrying. A provider timeout before any
// tool ran is exactly what the retry mechanism exists for, and collapsing the two would trade a
// double-send bug for a lost-work bug.
func TestCronWorker_OrdinaryFailureStillRetries(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, _ = store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, retry_count, max_retries, retry_delay_ms)
		 VALUES ('se3', 'digest-job', 'a1', 'interval', '', 60000, '{}', 1, 0, 3, 1000)`)

	worker := NewCronWorker(store, "test-instance", time.Minute,
		CronExecutorFunc(func(ctx context.Context, job *CronJob) error {
			return errors.New("provider timeout before any tool ran")
		}), nil)
	worker.tick(ctx)

	var retryCount int
	if err := store.QueryRowContext(ctx, `SELECT retry_count FROM cron_jobs WHERE id = 'se3'`).Scan(&retryCount); err != nil {
		t.Fatalf("scan retry_count: %v", err)
	}
	if retryCount != 1 {
		t.Errorf("retry_count = %d, want 1: a failure that committed nothing is what retries are FOR", retryCount)
	}
}

// The occurrence id is what lets a cron delivery carry an idempotency key that survives a retry
// without suppressing tomorrow's run (KOP-110 (#344)). It must be STABLE across the retries of one firing.
func TestCronWorker_RunOccurrenceIDIsStableAcrossRetries(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, _ = store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, retry_count, max_retries, retry_delay_ms)
		 VALUES ('occ1', 'digest', 'a1', 'interval', '', 60000, '{}', 1, 0, 3, 1000)`)

	var seen []string
	worker := NewCronWorker(store, "test-instance", time.Minute,
		CronExecutorFunc(func(_ context.Context, job *CronJob) error {
			seen = append(seen, job.RunOccurrenceID)
			return errors.New("transient failure")
		}), nil)

	worker.tick(ctx) // first attempt: mints
	// Make the retry due immediately rather than waiting out the backoff.
	_, _ = store.ExecContext(ctx, `UPDATE cron_jobs SET next_run_at = unixepoch('now', '-1 hour') * 1000 WHERE id = 'occ1'`)
	worker.tick(ctx) // retry of the SAME firing

	if len(seen) != 2 {
		t.Fatalf("expected two attempts, got %d (%v)", len(seen), seen)
	}
	if seen[0] == "" {
		t.Fatal("no occurrence id was minted on the first attempt: the delivery would carry no key at all")
	}
	if seen[0] != seen[1] {
		t.Errorf("the retry got a NEW occurrence id (%q -> %q): its delivery key differs, so the retry sends the operator a second copy of the same digest",
			seen[0], seen[1])
	}
}

// ...and it must CHANGE once the occurrence ends, or tomorrow's digest is deduped against today's
// and never delivered. That failure is worse than the duplicate: a silent delivery outage.
func TestCronWorker_RunOccurrenceIDChangesAfterTheOccurrenceEnds(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, _ = store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms, payload_json, enabled, retry_count, max_retries, retry_delay_ms)
		 VALUES ('occ2', 'digest', 'a1', 'interval', '', 60000, '{}', 1, 0, 3, 1000)`)

	var seen []string
	worker := NewCronWorker(store, "test-instance", time.Minute,
		CronExecutorFunc(func(_ context.Context, job *CronJob) error {
			seen = append(seen, job.RunOccurrenceID)
			return nil // succeeds: this occurrence ends
		}), nil)

	worker.tick(ctx)
	_, _ = store.ExecContext(ctx, `UPDATE cron_jobs SET next_run_at = unixepoch('now', '-1 hour') * 1000 WHERE id = 'occ2'`)
	worker.tick(ctx) // the NEXT firing

	if len(seen) != 2 {
		t.Fatalf("expected two firings, got %d (%v)", len(seen), seen)
	}
	if seen[0] == seen[1] {
		t.Errorf("the next firing reused occurrence id %q: its delivery is deduped against the previous run and never reaches the operator", seen[0])
	}
}
