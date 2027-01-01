package botcmd

import (
	"context"
	"time"

	"roboticus/internal/db"
)

// cronStatus summarizes scheduler health for the /status surface. It reports
// EXECUTIONS, not just failures: "0 ran/24h" makes a dead scheduler obvious,
// whereas a bare "0 failed/24h" reads as healthy when nothing executed at all.
type cronStatus struct {
	Jobs      int
	Ran24h    int
	Failed24h int
}

// cronStatusCounts computes the scheduler summary. The 24h windows filter on
// cron_runs.timestamp (the execution time column in the current schema).
func cronStatusCounts(ctx context.Context, store *db.Store) (cronStatus, error) {
	var st cronStatus
	if store == nil {
		return st, nil
	}
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM cron_jobs`).Scan(&st.Jobs); err != nil {
		return st, err
	}
	since := db.EpochMs(time.Now().Add(-24 * time.Hour))
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM cron_runs WHERE timestamp > ?`, since).Scan(&st.Ran24h); err != nil {
		return st, err
	}
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM cron_runs WHERE status = 'failed' AND timestamp > ?`, since).Scan(&st.Failed24h); err != nil {
		return st, err
	}
	return st, nil
}
