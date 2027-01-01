package botcmd

import (
	"context"
	"testing"

	"roboticus/internal/db"
)

func TestCronStatusCounts_ReportsRunsNotJustFailures(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/cron.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	mustExec := func(q string, args ...any) {
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	mustExec(`INSERT INTO cron_jobs (id,name,enabled,schedule_kind,agent_id,session_target,payload_json)
	          VALUES ('j1','news',1,'cron','duncan','main','{}'), ('j2','briefing',1,'cron','duncan','main','{}')`)
	// 2 runs in the last 24h (1 failed) + 1 old run that must be excluded.
	mustExec(`INSERT INTO cron_runs (id,job_id,status,timestamp) VALUES
	          ('r1','j1','success',unixepoch('now') * 1000),
	          ('r2','j1','failed',unixepoch('now', '-1 hours') * 1000),
	          ('r3','j2','success',unixepoch('now', '-2 days') * 1000)`)

	cs, err := cronStatusCounts(ctx, store)
	if err != nil {
		t.Fatalf("cronStatusCounts: %v", err)
	}
	if cs.Jobs != 2 {
		t.Errorf("jobs = %d, want 2", cs.Jobs)
	}
	if cs.Ran24h != 2 {
		t.Errorf("ran/24h = %d, want 2 (the old run is excluded)", cs.Ran24h)
	}
	if cs.Failed24h != 1 {
		t.Errorf("failed/24h = %d, want 1", cs.Failed24h)
	}
}

func TestCronStatusCounts_ZeroRunsIsVisible(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/cron0.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT INTO cron_jobs (id,name,enabled,schedule_kind,agent_id,session_target,payload_json)
	          VALUES ('j1','news',1,'cron','duncan','main','{}')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	cs, _ := cronStatusCounts(ctx, store)
	// 1 job, nothing ran — the dead-scheduler signal the incident needed.
	if cs.Jobs != 1 || cs.Ran24h != 0 || cs.Failed24h != 0 {
		t.Fatalf("got %+v, want jobs=1 ran=0 failed=0", cs)
	}
}

// A failing runs query must surface as an error, not as a silent count of 0.
// Otherwise a real DB fault is indistinguishable from an idle scheduler
// ("0 ran/24h"), masking the failure the /status surface exists to reveal.
func TestCronStatusCounts_RunsQueryErrorIsReturned(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/cronerr.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	// Jobs query must still succeed; only the runs query should fault.
	if _, err := store.ExecContext(ctx, `INSERT INTO cron_jobs (id,name,enabled,schedule_kind,agent_id,session_target,payload_json)
	          VALUES ('j1','news',1,'cron','duncan','main','{}')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Remove cron_runs so the run-count queries error at execution time.
	if _, err := store.ExecContext(ctx, `DROP TABLE cron_runs`); err != nil {
		t.Fatalf("drop cron_runs: %v", err)
	}

	if _, err := cronStatusCounts(ctx, store); err == nil {
		t.Fatal("expected an error when the runs query fails, got nil (a fault would read as an idle scheduler)")
	}
}
