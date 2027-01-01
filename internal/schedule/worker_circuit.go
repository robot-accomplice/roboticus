// Code organization: part of package schedule, split from worker.go by responsibility to honor the ~500-line cap.
package schedule

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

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
	nextRun := db.EpochMs(now.Add(cooldown))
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
