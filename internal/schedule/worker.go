package schedule

import (
	"context"
	"errors"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/errbus"
)

// CronWorker polls for due cron jobs and executes them with lease-based locking.
type CronWorker struct {
	store      *db.Store
	scheduler  *DurableScheduler
	instanceID string
	interval   time.Duration
	executor   CronExecutor
	errBus     *errbus.ErrorBus
	gate       FeatureGate

	leaseDuration   time.Duration
	leaseRenewEvery time.Duration

	// Test seams (nil in production, so behaviour is unchanged):
	//   newRenewTicker overrides the lease-renewal tick source so a test can drive
	//     renewal deterministically instead of on a wall clock (no background
	//     ticker flooding the single serialized writer).
	//   onLeaseRenewed, if set, is invoked after each renewal that actually
	//     extended the held lease, so a test can synchronize on the event instead
	//     of polling lease_expires_at.
	newRenewTicker func(time.Duration) (<-chan time.Time, func())
	onLeaseRenewed func()
	//   now overrides the clock the worker reads in tick and RunJobNow, so a test can place a run
	//     before, inside or after a late window or active-hours window.
	now func() time.Time
}

// CronExecutor defines how a cron job is executed.
type CronExecutor interface {
	Execute(ctx context.Context, job *CronJob) error
}

// CronExecutorFunc is a function adapter for CronExecutor.
type CronExecutorFunc func(ctx context.Context, job *CronJob) error

func (f CronExecutorFunc) Execute(ctx context.Context, job *CronJob) error { return f(ctx, job) }

// NewCronWorker creates a cron worker.
func NewCronWorker(store *db.Store, instanceID string, interval time.Duration, executor CronExecutor, errBus *errbus.ErrorBus) *CronWorker {
	return &CronWorker{
		store:           store,
		scheduler:       NewDurableScheduler(),
		instanceID:      instanceID,
		interval:        interval,
		executor:        executor,
		errBus:          errBus,
		leaseDuration:   db.DefaultCronLeaseDuration,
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

func (w *CronWorker) clock() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

func (w *CronWorker) tick(ctx context.Context) {
	now := w.clock()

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
		// The run policy acts after the claim, so exactly one instance records each decision, and the
		// claim has already advanced next_run_at past the slot being skipped or deferred.
		if d := decideRunPolicy(job, now); d.status != "" {
			w.applyPolicyDecision(ctx, job, now, d)
			w.releaseLease(ctx, job.ID)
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
	return w.executeJob(ctx, job, w.clock())
}

func (w *CronWorker) listEnabledJobs(ctx context.Context) ([]*CronJob, error) {
	rows, err := w.store.QueryContext(ctx,
		`SELECT id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms,
		        payload_json, enabled, last_run_at, next_run_at,
		        COALESCE(retry_count, 0), COALESCE(max_retries, 3), COALESCE(retry_delay_ms, 60000),
		        COALESCE(delivery_mode, 'none'), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, ''),
		        COALESCE(run_occurrence_id, ''), creator_authority, COALESCE(requires_feature, ''),
		        COALESCE(late_window_ms, 0), COALESCE(active_hours, ''), COALESCE(silent, 0),
		        COALESCE(model, ''), COALESCE(allow_fallback, 1)
		 FROM cron_jobs WHERE enabled = 1`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var jobs []*CronJob
	for rows.Next() {
		var job CronJob
		var creatorAuthority *string
		var intervalMs, lastRun, nextRun *int64
		var allowFallback int
		if err := rows.Scan(&job.ID, &job.Name, &job.AgentID, &job.Kind, &job.Expression,
			&intervalMs, &job.PayloadJSON, &job.Enabled, &lastRun, &nextRun,
			&job.RetryCount, &job.MaxRetries, &job.RetryDelayMs,
			&job.DeliveryMode, &job.DeliveryChannel, &job.DeliveryRecipient,
			&job.RunOccurrenceID, &creatorAuthority, &job.RequiresFeature,
			&job.LateWindowMs, &job.ActiveHours, &job.Silent,
			&job.Model, &allowFallback); err != nil {
			w.reportSchedulerErr(err, "list_jobs_scan")
			continue
		}
		allow := allowFallback != 0
		job.AllowFallback = &allow
		job.CreatorAuthority = db.CronCreatorAuthorityFromColumn(creatorAuthority)
		if intervalMs != nil {
			job.IntervalMs = *intervalMs
		}
		job.LastRunAt = db.TimePtrFromEpochMs(lastRun)
		job.NextRunAt = db.TimePtrFromEpochMs(nextRun)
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
	// A quiet run is a silent job that found nothing to report. It is a success, not an error: it
	// must not retry, dead-letter or count toward the circuit breaker.
	quiet := errors.Is(err, ErrQuietRun)
	if errors.Is(err, ErrJobStopped) {
		run.Status = CronRunStopped
		run.Reason = err.Error()
		log.Info().Str("job", job.Name).Str("job_id", job.ID).Int64("duration_ms", duration.Milliseconds()).Msg("cron job stopped during the run; result not delivered")
		// A deleted job has no row to attach the run to, so only a disabled job records one.
		if w.jobExists(ctx, job.ID) {
			w.recordRun(ctx, run)
		}
		return nil
	}
	if err != nil && !quiet {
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
	if quiet {
		run.Status = CronRunQuiet
		run.Reason = quietRunReason
	}
	log.Info().Str("job", job.Name).Str("job_id", job.ID).Str("agent_id", job.AgentID).Int64("duration_ms", duration.Milliseconds()).Str("status", string(run.Status)).Msg("cron job completed")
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
		w.errBus.ReportIfErr(err, "scheduler", op, errbus.SevWarning)
	}
}

func (w *CronWorker) loadEnabledJob(ctx context.Context, jobID string) (*CronJob, error) {
	row := w.store.QueryRowContext(ctx,
		`SELECT id, name, agent_id, schedule_kind, schedule_expr, schedule_every_ms,
		        payload_json, enabled, last_run_at, next_run_at,
		        COALESCE(retry_count, 0), COALESCE(max_retries, 3), COALESCE(retry_delay_ms, 60000),
		        COALESCE(delivery_mode, 'none'), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, ''),
		        creator_authority, COALESCE(requires_feature, ''),
		        COALESCE(late_window_ms, 0), COALESCE(active_hours, ''), COALESCE(silent, 0)
		 FROM cron_jobs
		 WHERE id = ? AND enabled = 1`,
		jobID,
	)

	var job CronJob
	var creatorAuthority *string
	var intervalMs, lastRun, nextRun *int64
	if err := row.Scan(&job.ID, &job.Name, &job.AgentID, &job.Kind, &job.Expression,
		&intervalMs, &job.PayloadJSON, &job.Enabled, &lastRun, &nextRun,
		&job.RetryCount, &job.MaxRetries, &job.RetryDelayMs,
		&job.DeliveryMode, &job.DeliveryChannel, &job.DeliveryRecipient, &creatorAuthority, &job.RequiresFeature,
		&job.LateWindowMs, &job.ActiveHours, &job.Silent); err != nil {
		return nil, err
	}
	job.CreatorAuthority = db.CronCreatorAuthorityFromColumn(creatorAuthority)
	if intervalMs != nil {
		job.IntervalMs = *intervalMs
	}
	job.LastRunAt = db.TimePtrFromEpochMs(lastRun)
	job.NextRunAt = db.TimePtrFromEpochMs(nextRun)
	return &job, nil
}

// completeOneShot disables a one-shot (ScheduleAt) job after it has run, so a
// "run once" task runs exactly once instead of re-firing every tick. This is
// completion, not a circuit-breaker disable: the job did its job.
func (w *CronWorker) completeOneShot(ctx context.Context, job *CronJob, now time.Time) {
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET enabled = 0, last_status = 'completed', next_run_at = NULL,
		        last_run_at = ?, lease_holder = NULL, lease_expires_at = NULL WHERE id = ?`,
		db.EpochMs(now), job.ID); err != nil {
		w.reportSchedulerErr(err, "complete_one_shot")
		return
	}
	log.Info().Str("job", job.Name).Str("job_id", job.ID).Msg("one-shot cron job completed; disabled (runs once)")
}

func (w *CronWorker) recordRun(ctx context.Context, run *CronRun) {
	_, err := w.store.ExecContext(ctx,
		`INSERT INTO cron_runs (job_id, status, duration_ms, error_msg, timestamp, reason)
		 VALUES (?, ?, ?, ?, ?, NULLIF(?, ''))`,
		run.JobID, run.Status, run.DurationMs, run.ErrorMsg,
		db.EpochMs(run.Timestamp), run.Reason)
	if err != nil {
		w.errBus.ReportIfErr(err, "scheduler", "record_run", errbus.SevWarning)
	}
}

func (w *CronWorker) jobExists(ctx context.Context, id string) bool {
	_, found, err := db.NewCronRepository(w.store).JobEnabled(ctx, id)
	return err == nil && found
}

func (w *CronWorker) updateLastRun(ctx context.Context, job *CronJob, now time.Time) {
	nextRun := w.scheduler.CalculateNextRun(job, now)
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET last_run_at = ?, next_run_at = ? WHERE id = ?`,
		db.EpochMs(now), db.EpochMsPtr(nextRun), job.ID); err != nil {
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

	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET retry_count = ?, next_run_at = ?, last_run_at = ? WHERE id = ?`,
		newCount, db.EpochMs(retryAt), db.EpochMs(now), job.ID); err != nil {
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
