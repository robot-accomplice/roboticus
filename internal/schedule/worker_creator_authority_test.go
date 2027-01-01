package schedule

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// Both worker loaders (the scheduled tick and run-now) must hand executors the job's stored
// creator authority. A loader that dropped the column would give every job the zero value
// (External) and break legacy operator jobs; one that defaulted it high would reopen the defect.
func TestCronWorker_LoadsCreatorAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	rows := []struct {
		id     string
		stored any
		want   core.AuthorityLevel
	}{
		{"peer-job", "Peer", core.AuthorityPeer},
		{"legacy-job", nil, core.AuthoritySelfGenerated},
		{"garbage-job", "Root", core.AuthorityExternal},
	}
	for _, r := range rows {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, payload_json, enabled, next_run_at, creator_authority)
			 VALUES (?, ?, 'a1', 'cron', '*/15 * * * *', '{}', 1, unixepoch('2026-01-01T00:00:00Z') * 1000, ?)`, r.id, r.id, r.stored); err != nil {
			t.Fatalf("insert %s: %v", r.id, err)
		}
	}

	seen := map[string]core.AuthorityLevel{}
	exec := CronExecutorFunc(func(_ context.Context, job *CronJob) error {
		seen[job.ID] = job.CreatorAuthority
		return nil
	})
	w := NewCronWorker(store, "test-inst", time.Second, exec, nil)

	w.tick(ctx)
	for _, r := range rows {
		if got, ok := seen[r.id]; !ok || got != r.want {
			t.Fatalf("scheduled tick: %s creator authority = %v (ran=%v), want %v", r.id, got, ok, r.want)
		}
	}

	clear(seen)
	if err := w.RunJobNow(ctx, "peer-job"); err != nil {
		t.Fatalf("run now: %v", err)
	}
	if got := seen["peer-job"]; got != core.AuthorityPeer {
		t.Fatalf("run-now loader: creator authority = %v, want Peer", got)
	}
}
