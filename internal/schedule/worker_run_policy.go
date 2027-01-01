package schedule

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// quietRunReason is the cron_runs.reason of a silent run that had nothing to report.
const quietRunReason = "silent run: nothing to report"

// applyPolicyDecision records a run the policy stopped and moves the job's schedule on. It writes
// one cron_runs row per decision, sets last_status and last_error to the decision, and logs it, so
// an operator can tell a skipped or deferred run from a lost one.
//
// The claim has already advanced next_run_at to the next regular slot. A deferral moves it to the
// active-hours opening instead. A one-shot that is stopped without a later opening (a missed run,
// or an unreadable window) is over, so it is disabled; else it would be due on every tick.
func (w *CronWorker) applyPolicyDecision(ctx context.Context, job *CronJob, now time.Time, d policyDecision) {
	w.recordRun(ctx, &CronRun{JobID: job.ID, Status: d.status, Reason: d.reason, Timestamp: now})

	var err error
	switch {
	case job.Kind == ScheduleAt && d.deferUntil == nil:
		_, err = w.store.ExecContext(ctx,
			`UPDATE cron_jobs SET enabled = 0, last_status = ?, last_error = ?, next_run_at = NULL WHERE id = ?`,
			string(d.status), d.reason, job.ID)
	case d.deferUntil != nil:
		next := *d.deferUntil
		if job.Kind == ScheduleCron {
			// The first cron slot at or after the opening, not the opening itself: an hourly job
			// with an 08:30 opening next runs at 09:00.
			if slot := w.scheduler.CalculateNextRun(job, next.Add(-time.Minute)); slot != nil {
				next = *slot
			}
		}
		_, err = w.store.ExecContext(ctx,
			`UPDATE cron_jobs SET last_status = ?, last_error = ?, next_run_at = ? WHERE id = ?`,
			string(d.status), d.reason, db.EpochMs(next), job.ID)
	default:
		_, err = w.store.ExecContext(ctx,
			`UPDATE cron_jobs SET last_status = ?, last_error = ? WHERE id = ?`,
			string(d.status), d.reason, job.ID)
	}
	if err != nil {
		w.reportSchedulerErr(err, "apply_run_policy")
	}
	log.Info().Str("job", job.Name).Str("job_id", job.ID).Str("status", string(d.status)).
		Str("reason", d.reason).Msg("cron run policy: run not executed")
}
