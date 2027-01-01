package schedule

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

// Cron-expression jobs persist NULL schedule_every_ms (only interval jobs set
// it). Production jobs created via the cron tool/API take this shape, so the
// worker must list and execute them; a scan failure here silently starves the
// whole scheduler (observed in production: no cron runs after 2026-04-06).
func TestCronWorkerTick_CronJobWithNullIntervalMs_Executes(t *testing.T) {
	store := testutil.TempStore(t)
	bgCtx := context.Background()

	_, err := store.ExecContext(bgCtx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, payload_json, enabled, next_run_at)
		 VALUES ('null-ms', 'briefing', 'a1', 'cron', '*/15 * * * *', '{}', 1, unixepoch('2026-01-01T00:00:00Z') * 1000)`)
	if err != nil {
		t.Fatalf("insert job: %v", err)
	}

	var executedID string
	exec := CronExecutorFunc(func(ctx context.Context, job *CronJob) error {
		executedID = job.ID
		return nil
	})

	w := NewCronWorker(store, "test-inst", time.Second, exec, nil)
	w.tick(bgCtx)

	if executedID != "null-ms" {
		t.Fatal("cron job with NULL schedule_every_ms was not executed: listEnabledJobs dropped it")
	}
}
