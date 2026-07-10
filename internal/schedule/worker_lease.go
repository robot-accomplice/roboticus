package schedule

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"
)

func (w *CronWorker) acquireLease(ctx context.Context, jobID string) bool {
	// Use inline lease columns on cron_jobs (matches roboticus approach).
	// Atomically claim the job if unleased or if the previous lease has expired.
	res, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs
		 SET lease_holder = ?, lease_expires_at = datetime('now', ?)
		 WHERE id = ? AND (lease_holder IS NULL OR lease_expires_at < datetime('now'))`,
		w.instanceID, sqliteLeaseModifier(w.effectiveLeaseDuration()), jobID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (w *CronWorker) claimJobExecution(ctx context.Context, job *CronJob, now time.Time) bool {
	nextRun := w.scheduler.CalculateNextRun(job, now)
	var nextRunStr *string
	if nextRun != nil {
		s := nextRun.UTC().Format(time.RFC3339)
		nextRunStr = &s
	}
	res, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs
		 SET lease_holder = ?, lease_expires_at = datetime('now', ?), next_run_at = ?
		 WHERE id = ? AND (lease_holder IS NULL OR lease_expires_at < datetime('now'))`,
		w.instanceID, sqliteLeaseModifier(w.effectiveLeaseDuration()), nextRunStr, job.ID)
	if err != nil {
		w.reportSchedulerErr(err, "claim_job")
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func (w *CronWorker) renewLease(ctx context.Context, jobID string) {
	res, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET lease_expires_at = datetime('now', ?)
		 WHERE id = ? AND lease_holder = ?`,
		sqliteLeaseModifier(w.effectiveLeaseDuration()), jobID, w.instanceID)
	if err != nil {
		w.reportSchedulerErr(err, "renew_lease")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		log.Warn().Str("job_id", jobID).Str("instance", w.instanceID).Msg("cron worker: lease renewal found no matching held lease")
		return
	}
	if w.onLeaseRenewed != nil {
		w.onLeaseRenewed()
	}
}

func (w *CronWorker) releaseLease(ctx context.Context, jobID string) {
	if _, err := w.store.ExecContext(ctx,
		`UPDATE cron_jobs SET lease_holder = NULL, lease_expires_at = NULL
		 WHERE id = ? AND lease_holder = ?`,
		jobID, w.instanceID); err != nil {
		w.reportSchedulerErr(err, "release_lease")
	}
}

func (w *CronWorker) startLeaseRenewal(ctx context.Context, jobID string) func() {
	interval := w.effectiveLeaseRenewEvery()
	renewCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	tickC, stopTicker := w.renewTicker(interval)
	go func() {
		defer close(done)
		defer stopTicker()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-tickC:
				w.renewLease(renewCtx, jobID)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// renewTicker builds the lease-renewal tick source and its stop function. In
// production this is a real time.Ticker; tests override newRenewTicker to drive
// renewal deterministically without a wall-clock ticker.
func (w *CronWorker) renewTicker(interval time.Duration) (<-chan time.Time, func()) {
	if w.newRenewTicker != nil {
		return w.newRenewTicker(interval)
	}
	t := time.NewTicker(interval)
	return t.C, t.Stop
}

func (w *CronWorker) effectiveLeaseDuration() time.Duration {
	if w.leaseDuration <= 0 {
		return 60 * time.Second
	}
	return w.leaseDuration
}

func (w *CronWorker) effectiveLeaseRenewEvery() time.Duration {
	if w.leaseRenewEvery > 0 {
		return w.leaseRenewEvery
	}
	duration := w.effectiveLeaseDuration()
	if duration < 3*time.Second {
		return time.Second
	}
	return duration / 3
}

func sqliteLeaseModifier(duration time.Duration) string {
	seconds := int64(duration / time.Second)
	if duration%time.Second != 0 {
		seconds++
	}
	if seconds < 1 {
		seconds = 1
	}
	return fmt.Sprintf("+%d seconds", seconds)
}
