package agency_test

import (
	"context"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestSchedulerProvider_CandidatesFromFailedAndDueCronJobs(t *testing.T) {
	store := testAgencyStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, last_status, consecutive_errors, next_run_at, last_error)
VALUES
  ('cron-failed', 'daily security briefing', 1, 'cron', '0 8 * * *', 'agent-1', '{}', 'failed', 2, datetime('now', '+1 hour'), 'provider failed'),
  ('cron-due', 'news threat monitor', 1, 'cron', '0 6 * * *', 'agent-1', '{}', '', 0, datetime('now', '-1 hour'), ''),
  ('cron-disabled', 'disabled job', 0, 'cron', '* * * * *', 'agent-1', '{}', 'failed', 3, datetime('now', '-1 hour'), '')`); err != nil {
		t.Fatalf("seed cron jobs: %v", err)
	}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	candidates, err := agency.NewSchedulerProvider(db.NewAgencyCandidateRepository(store)).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates = %d, want 2: %#v", len(candidates), candidates)
	}

	failed := candidates[0]
	if failed.ID != "scheduler-diagnose-cron-failed" {
		t.Fatalf("first candidate id = %q", failed.ID)
	}
	if failed.ActionClass != "diagnose" || failed.RequiresWrite || failed.ExternalEffect {
		t.Fatalf("failed candidate should be read-only diagnostic: %#v", failed)
	}

	due := candidates[1]
	if due.ID != "scheduler-catchup-cron-due" {
		t.Fatalf("second candidate id = %q", due.ID)
	}
	if due.ActionClass != "queue_scheduler_job" || !due.RequiresWrite || !due.ExternalEffect {
		t.Fatalf("due candidate should require write/external policy: %#v", due)
	}
}

func TestSchedulerProvider_DisabledWhenSchedulerScopeNotAllowed(t *testing.T) {
	store := testAgencyStore(t)
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	cfg.AllowedScopes = []string{"memory"}

	candidates, err := agency.NewSchedulerProvider(db.NewAgencyCandidateRepository(store)).Candidates(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("candidates = %d, want 0", len(candidates))
	}
}

func testAgencyStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
