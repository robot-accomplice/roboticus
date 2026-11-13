package schedule

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/db"
)

// CronWorker polls for due cron jobs and executes them with lease-based locking.
type CronWorker struct {
	store      *db.Store
	scheduler  *DurableScheduler
	instanceID string
	interval   time.Duration
	executor   CronExecutor
	errBus     *core.ErrorBus
	gate       FeatureGate

	leaseDuration   time.Duration
	leaseRenewEvery time.Duration

	// Test seams (nil in production, so behaviour is unchanged):
	//   newRenewTicker overrides the lease-renewal tick source so a test can drive
	//     renewal deterministically instead of on a wall clock (no background
	//     ticker flooding the single serialized writer).
	//   onLeaseRenewed, if set, is invoked after each renewal that actually
	//     extended the held lease, so a test can synchronize on the event instead
	//     of polling the whole-second-rounded lease_expires_at.
	newRenewTicker func(time.Duration) (<-chan time.Time, func())
	onLeaseRenewed func()
}

// CronExecutor defines how a cron job is executed.
type CronExecutor interface {
	Execute(ctx context.Context, job *CronJob) error
}

// CronExecutorFunc is a function adapter for CronExecutor.
type CronExecutorFunc func(ctx context.Context, job *CronJob) error

func (f CronExecutorFunc) Execute(ctx context.Context, job *CronJob) error { return f(ctx, job) }

// NewCronWorker creates a cron worker.
func NewCronWorker(store *db.Store, instanceID string, interval time.Duration, executor CronExecutor, errBus *core.ErrorBus) *CronWorker {
	return &CronWorker{
		store:           store,
		scheduler:       NewDurableScheduler(),
		instanceID:      instanceID,
		interval:        interval,
		executor:        executor,
		errBus:          errBus,
		leaseDuration:   60 * time.Second,
		leaseRenewEvery: 20 * time.Second,
	}
}

// Run starts the cron worker loop. Blocks until context is cancelled.
func (w *CronWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	log.Info().Str("instance", w.instanceID).Dur("interval", w.interval).Msg("cron worker started")

	for {
		select {
		case <-ctx.Done():
			log.Info().Msg("cron worker stopping")
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

func (w *CronWorker) tick(ctx context.Context) {
	now := time.Now()

	jobs, err := w.listEnabledJobs(ctx)
	if err != nil {
		log.Warn().Err(err).Msg("cron worker: failed to list jobs")
		return
	}

	for _, job := range jobs {
		if !w.scheduler.IsDue(job, now) {
			continue
		}
		if err := w.featureBlock(ctx, job); err != nil {
			logFeatureBlock(job, err)
			continue
		}

		if !w.claimJobExecution(ctx, job, now) {
			continue
		}
		if err := w.executeJob(ctx, job, now); err != nil {
			// executeJob already records run history and retry state; here we only
			// preserve visibility for the worker loop.
			log.Debug().Err(err).Str("job_id", job.ID).Msg("cron worker: job execution returned error")
		}
		w.releaseLease(ctx, job.ID)
	}
}

// RunJobNow executes a single enabled cron job through the same lease/run-history
// lifecycle used by the durable worker loop.
func (w *CronWorker) RunJobNow(ctx context.Context, jobID string) error {
	job, err := w.loadEnabledJob(ctx, jobID)
	if err != nil {
		return err
	}
	if err := w.featureBlock(ctx, job); err != nil {
		logFeatureBlock(job, err)
		return err
	}
	if !w.acquireLease(ctx, job.ID) {
		return &LeaseError{JobID: job.ID, Holder: "another instance"}
	}
	defer w.releaseLease(ctx, job.ID)
	return w.executeJob(ctx, job, time.Now())
}

func (w *CronWorker) listEnabledJobs(ctx context.Context) ([]*CronJob, error) {
	rows, err := w.store.QueryContext(ctx,
		`SELECT id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms,
		        payload_json, enabled, last_run_at, next_run_at,
		        COALESCE(retry_count, 0), COALESCE(max_retries, 3), COALESCE(retry_delay_ms, 60000),
		        COALESCE(delivery_mode, 'none'), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, ''),
		        COALESCE(run_occurrence_id, ''), creator_authority, COALESCE(requires_feature, '')
		 FROM cron_jobs WHERE enabled = 1`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var jobs []*CronJob
	for rows.Next() {
		var job CronJob
		var lastRun, nextRun, creatorAuthority *string
		var intervalMs *int64
		if err := rows.Scan(&job.ID, &job.Name, &job.AgentID, &job.Kind, &job.Expression,
			&intervalMs, &job.PayloadJSON, &job.Enabled, &lastRun, &nextRun,
			&job.RetryCount, &job.MaxRetries, &job.RetryDelayMs,
			&job.DeliveryMode, &job.DeliveryChannel, &job.DeliveryRecipient,
			&job.RunOccurrenceID, &creatorAuthority, &job.RequiresFeature); err != nil {
			w.reportSchedulerErr(err, "list_jobs_scan")
			continue
		}
		job.CreatorAuthority = db.CronCreatorAuthorityFromColumn(creatorAuthority)
		if intervalMs != nil {
			job.IntervalMs = *intervalMs
		}
		if lastRun != nil {
			t, _ := time.Parse(time.RFC3339, *lastRun)
			job.LastRunAt = &t
		}
		if nextRun != nil {
			t, _ := time.Parse(time.RFC3339, *nextRun)
			job.NextRunAt = &t
		}
		jobs = append(jobs, &job)
	}
	return jobs, nil
}

func (w *CronWorker) executeJob(ctx context.Context, job *CronJob, now time.Time) error {
	stopLeaseRenewal := w.startLeaseRenewal(ctx, job.ID)
	defer stopLeaseRenewal()

	w.ensureRunOccurrence(ctx, job)

	start := time.Now()
	err := w.executor.Execute(ctx, job)
	duration := time.Since(start)

	run := &CronRun{
		JobID:      job.ID,
		DurationMs: duration.Milliseconds(),
		Timestamp:  now,
	}
	if err != nil {
		run.Status = CronRunFailed
		run.ErrorMsg = err.Error()
		log.Warn().Str("job", job.Name).Str("job_id", job.ID).Str("agent_id", job.AgentID).Err(err).Int64("duration_ms", duration.Milliseconds()).Msg("cron job failed")
		w.recordRun(ctx, run)
		// Circuit breaker as SOFT degradation, not a permanent disable: a job that
		// fails this many times in a row stops hammering every cycle (the runaway:
		// every-minute firing for 9h, burning paid inference + 285 messages), but
		// stays enabled and self-heals on its next success — so we never trade a
		// runaway for a sticky/permanent failure that needs manual recovery.
		if count := w.bumpConsecutiveErrors(ctx, job.ID); count >= cronCircuitBreakerThreshold {
			w.applyCircuitBackoff(ctx, job, now, count)
			return err
		}
		// AT-MOST-ONCE for anything that touched the outside world. A retry re-runs the entire
		// agentic turn, so if a side-effecting tool already committed in this attempt -- the loop
		// sent the mail and THEN tripped a guard -- replaying it would send that mail again, up to
		// MaxRetries times. Such a failure is terminal for this run: it goes to the operator, not
		// back on the queue. Every other failure still retries, which is the point of distinguishing
		// them. (KOP-100 (#334))
		if errors.Is(err, ErrSideEffectCommitted) {
			w.deadLetter(ctx, job, now, err)
			return err
		}
		w.handleRetry(ctx, job, now)
		return err
	}

	run.Status = CronRunSuccess
	log.Info().Str("job", job.Name).Str("job_id", job.ID).Str("agent_id", job.AgentID).Int64("duration_ms", duration.Milliseconds()).Msg("cron job completed")
	w.recordRun(ctx, run)
	w.resetConsecutiveErrors(ctx, job.ID)
	w.resetRetry(ctx, job.ID)
	if job.Kind == ScheduleAt {
		// One-shot ("run once") semantics: a ScheduleAt job runs exactly once, then
		// disables itself. Without this it re-fires every tick forever — EvaluateAt
		// stays true once the timestamp passes and CalculateNextRun returns the past
		// timestamp. Disabling a COMPLETED one-shot is correct (not a sticky failure).
		w.completeOneShot(ctx, job, now)
	} else {
		w.updateLastRun(ctx, job, now)
	}
	return nil
}

func (w *CronWorker) reportSchedulerErr(err error, op string) {
	if w.errBus != nil {
		w.errBus.ReportIfErr(err, "scheduler", op, core.SevWarning)
	}
}

func (w *CronWorker) loadEnabledJob(ctx context.Context, jobID string) (*CronJob, error) {
	row := w.store.QueryRowContext(ctx,
		`SELECT id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms,
		        payload_json, enabled, last_run_at, next_run_at,
		        COALESCE(retry_count, 0), COALESCE(max_retries, 3), COALESCE(retry_delay_ms, 60000),
		        COALESCE(delivery_mode, 'none'), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, ''),
		        creator_authority, COALESCE(requires_feature, '')
		 FROM cron_jobs
		 WHERE id = ? AND enabled = 1`,
		jobID,
	)

	var job CronJob
	var lastRun, nextRun, creatorAuthority *string
	var intervalMs *int64
	if err := row.Scan(&job.ID, &job.Name, &job.AgentID, &job.Kind, &job.Expression,
		&intervalMs, &job.PayloadJSON, &job.Enabled, &lastRun, &nextRun,
		&job.RetryCount, &job.MaxRetries, &job.RetryDelayMs,
		&job.DeliveryMode, &job.DeliveryChannel, &job.DeliveryRecipient, &creatorAuthority, &job.RequiresFeature); err != nil {
		return nil, err
	}
	job.CreatorAuthority = db.CronCreatorAuthorityFromColumn(creatorAuthority)
	if intervalMs != nil {
		job.IntervalMs = *intervalMs
	}
	if lastRun != nil {
		t, _ := time.Parse(time.RFC3339, *lastRun)
		job.LastRunAt = &t
	}
	if nextRun != nil {
		t, _ := time.Parse(time.RFC3339, *nextRun)
		job.NextRunAt = &t
	}
	return &job, nil
}

const (
	// cronCircuitBreakerThreshold is the consecutive-failure count after which a job
	// enters SOFT backoff (not a permanent disable). A genuinely broken job (e.g. a
	// one-shot-as-recurring job in a tool-starved lockout) keeps failing; this stops
	// it firing every cycle while still letting it recover if the cause is fixed.
	cronCircuitBreakerThreshold = 5
	cronBackoffBaseCooldown     = 5 * time.Minute
	cronBackoffMaxCooldown      = 6 * time.Hour
)

// bumpConsecutiveErrors increments the job's consecutive-failure counter and
// returns the new value.
func (w *CronWorker) bumpConsecutiveErrors(ctx context.Context, jobID string) int {
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET consecutive_errors = consecutive_errors + 1 WHERE id = ?`, jobID); err != nil {
		w.reportSchedulerErr(err, "bump_consecutive_errors")
		return 0
	}
	var n int
	if err := w.store.QueryRowContext(ctx,
		`SELECT COALESCE(consecutive_errors, 0) FROM cron_jobs WHERE id = ?`, jobID).Scan(&n); err != nil {
		w.reportSchedulerErr(err, "read_consecutive_errors")
		return 0
	}
	return n
}

// resetConsecutiveErrors clears the failure counter after a successful run — the
// self-heal that closes the circuit and restores normal cadence.
func (w *CronWorker) resetConsecutiveErrors(ctx context.Context, jobID string) {
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET consecutive_errors = 0 WHERE id = ?`, jobID); err != nil {
		w.reportSchedulerErr(err, "reset_consecutive_errors")
	}
}

// applyCircuitBackoff is SOFT degradation, not a permanent disable: after a job
// fails cronCircuitBreakerThreshold times in a row it is paused with an
// exponentially growing (capped) cooldown via next_run_at, but stays ENABLED and
// self-heals on its next success. This stops a broken job hammering every cycle
// without trading the runaway for a sticky/permanent failure that needs a manual
// daemon restart to clear.
func (w *CronWorker) applyCircuitBackoff(ctx context.Context, job *CronJob, now time.Time, failures int) {
	cooldown := cronBackoffBaseCooldown
	for i := cronCircuitBreakerThreshold; i < failures && cooldown < cronBackoffMaxCooldown; i++ {
		cooldown *= 2
	}
	if cooldown > cronBackoffMaxCooldown {
		cooldown = cronBackoffMaxCooldown
	}
	nextRun := now.Add(cooldown).UTC().Format(time.RFC3339)
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET last_status = 'backoff', last_error = ?, next_run_at = ?,
		        lease_holder = NULL, lease_expires_at = NULL WHERE id = ?`,
		fmt.Sprintf("circuit backoff: %d consecutive failures, paused %s (self-heals on next success)", failures, cooldown),
		nextRun, job.ID); err != nil {
		w.reportSchedulerErr(err, "circuit_backoff")
		return
	}
	w.resetRetry(ctx, job.ID)
	log.Warn().Str("job", job.Name).Str("job_id", job.ID).Int("consecutive_errors", failures).
		Dur("cooldown", cooldown).Msg("cron circuit backoff: job paused (soft degradation, self-heals on next success)")
}

// completeOneShot disables a one-shot (ScheduleAt) job after it has run, so a
// "run once" task runs exactly once instead of re-firing every tick. This is
// completion, not a circuit-breaker disable: the job did its job.
func (w *CronWorker) completeOneShot(ctx context.Context, job *CronJob, now time.Time) {
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET enabled = 0, last_status = 'completed', next_run_at = NULL,
		        last_run_at = ?, lease_holder = NULL, lease_expires_at = NULL WHERE id = ?`,
		now.UTC().Format(time.RFC3339), job.ID); err != nil {
		w.reportSchedulerErr(err, "complete_one_shot")
		return
	}
	log.Info().Str("job", job.Name).Str("job_id", job.ID).Msg("one-shot cron job completed; disabled (runs once)")
}

func (w *CronWorker) recordRun(ctx context.Context, run *CronRun) {
	_, err := w.store.ExecContext(ctx,
		`INSERT INTO cron_runs (job_id, status, duration_ms, error_msg, timestamp)
		 VALUES (?, ?, ?, ?, ?)`,
		run.JobID, run.Status, run.DurationMs, run.ErrorMsg,
		run.Timestamp.UTC().Format(time.RFC3339))
	if err != nil {
		w.errBus.ReportIfErr(err, "scheduler", "record_run", core.SevWarning)
	}
}

func (w *CronWorker) updateLastRun(ctx context.Context, job *CronJob, now time.Time) {
	nextRun := w.scheduler.CalculateNextRun(job, now)
	var nextRunStr *string
	if nextRun != nil {
		s := nextRun.UTC().Format(time.RFC3339)
		nextRunStr = &s
	}
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET last_run_at = ?, next_run_at = ? WHERE id = ?`,
		now.UTC().Format(time.RFC3339), nextRunStr, job.ID); err != nil {
		w.reportSchedulerErr(err, "update_last_run")
	}
}

// handleRetry increments the retry counter and schedules a retry with
// exponential backoff, or records exhaustion when max retries are exceeded.
func (w *CronWorker) handleRetry(ctx context.Context, job *CronJob, now time.Time) {
	newCount := job.RetryCount + 1
	maxRetries := job.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}

	if newCount > maxRetries {
		// Exhausted — record final status and advance to next regular run.
		w.recordRun(ctx, &CronRun{
			JobID:     job.ID,
			Status:    "exhausted",
			ErrorMsg:  "max retries exceeded",
			Timestamp: now,
		})
		w.resetRetry(ctx, job.ID)
		w.updateLastRun(ctx, job, now)
		log.Error().Str("job", job.Name).Int("retries", maxRetries).Msg("cron job retries exhausted")
		return
	}

	// Exponential backoff: delay * 2^(retryCount-1).
	delayMs := job.RetryDelayMs
	if delayMs <= 0 {
		delayMs = 60000
	}
	backoff := delayMs
	for i := 1; i < newCount; i++ {
		backoff *= 2
	}
	retryAt := now.Add(time.Duration(backoff) * time.Millisecond)
	retryStr := retryAt.UTC().Format(time.RFC3339)

	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET retry_count = ?, next_run_at = ?, last_run_at = ? WHERE id = ?`,
		newCount, retryStr, now.UTC().Format(time.RFC3339), job.ID); err != nil {
		w.reportSchedulerErr(err, "handle_retry")
	}

	log.Debug().Str("job", job.Name).Int("retry", newCount).Time("retry_at", retryAt).Msg("cron job scheduled for retry")
}

// resetRetry resets the retry counter on successful execution.
// resetRetry ends the current occurrence: the retry counter goes to zero and the occurrence id is
// cleared, so the NEXT firing mints a fresh one and its delivery is not deduped against this one.
//
// Clearing here rather than at each caller is deliberate: resetRetry is already called from every
// path that ends an occurrence (success, retry exhaustion, dead-letter), so the two facts stay
// together instead of becoming a rule someone has to remember at three sites.
func (w *CronWorker) resetRetry(ctx context.Context, jobID string) {
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET retry_count = 0, run_occurrence_id = NULL WHERE id = ?`, jobID); err != nil {
		w.reportSchedulerErr(err, "reset_retry")
	}
}

// ensureRunOccurrence mints an occurrence id when this is a job's FIRST attempt at a firing, and
// leaves an existing one alone so every retry of that firing shares it.
//
// retry_count is the discriminator because it already has exactly the lifecycle needed: incremented
// per retry, reset when the occurrence ends. Reusing it means there is one notion of "same firing"
// rather than two that can disagree.
func (w *CronWorker) ensureRunOccurrence(ctx context.Context, job *CronJob) {
	if job.RunOccurrenceID != "" {
		return
	}
	job.RunOccurrenceID = db.NewID()
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET run_occurrence_id = ? WHERE id = ?`, job.RunOccurrenceID, job.ID); err != nil {
		// A failed write means a crash mid-occurrence would mint a new id on recovery and allow one
		// duplicate delivery. Surface it rather than proceeding as if the guarantee holds.
		w.reportSchedulerErr(err, "mint_run_occurrence")
	}
}

// ErrSideEffectCommitted marks a cron failure that must NOT be retried because the attempt already
// committed something the outside world saw: an email sent, a message delivered, a payment made.
//
// The executor decides this (it is the layer that knows which tools ran and how they are classified)
// and signals it by wrapping. The worker only has to honour it, which keeps the scheduler free of
// any knowledge of what a tool is.
var ErrSideEffectCommitted = errors.New("cron run committed a side effect and cannot be retried")

// deadLetter ends a job's current run terminally: the failure is recorded, the retry counter is
// cleared, and the schedule advances to the next regular occurrence.
//
// It does NOT disable the job. A daily digest that failed after sending one mail must not be retried
// today, and must still run tomorrow; disabling it would convert a single bad run into a silent
// outage the operator discovers days later. The at-most-once guarantee is per RUN, not per job.
func (w *CronWorker) deadLetter(ctx context.Context, job *CronJob, now time.Time, cause error) {
	w.recordRun(ctx, &CronRun{
		JobID:     job.ID,
		Status:    CronRunDeadLettered,
		ErrorMsg:  cause.Error(),
		Timestamp: now,
	})
	w.resetRetry(ctx, job.ID)
	w.updateLastRun(ctx, job, now)
	log.Error().Str("job", job.Name).Str("job_id", job.ID).Err(cause).
		Msg("cron job dead-lettered: the attempt already committed a side effect, so replaying it would repeat that side effect. The job stays enabled and runs again on its next schedule; review this run and re-run manually if needed.")
}
