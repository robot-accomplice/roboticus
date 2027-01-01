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
  ('cron-failed', 'daily security briefing', 1, 'cron', '0 8 * * *', 'agent-1', '{}', 'failed', 2, unixepoch('now', '+1 hour') * 1000, 'provider failed'),
  ('cron-due', 'news threat monitor', 1, 'cron', '0 6 * * *', 'agent-1', '{}', '', 0, unixepoch('now', '-1 hour') * 1000, ''),
  ('cron-disabled', 'disabled job', 0, 'cron', '* * * * *', 'agent-1', '{}', 'failed', 3, unixepoch('now', '-1 hour') * 1000, '')`); err != nil {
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

// A broadly-failing scheduler must yield ONE triage action, not one per job.
//
// Encodes WHY: when the scheduler itself is down, every job fails at once. The
// per-job branch then emits a diagnostic action for each failure, and each of those
// needs the same broken scheduler to run, so the queue grows without bound while
// burying the single finding that matters. It also emits queue_scheduler_job
// actions (RequiresWrite, ExternalEffect) that push MORE work into the broken
// runner. Triage first, and hold every other scheduler action until it is resolved.
func TestSchedulerProvider_SystemicFailureYieldsSingleTriageNotPerJobFanout(t *testing.T) {
	store := testAgencyStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, last_status, consecutive_errors, next_run_at, last_error)
VALUES
  ('c1', 'job one',   1, 'cron', '0 8 * * *', 'agent-1', '{}', 'failed', 2, unixepoch('now', '+1 hour') * 1000, 'scheduler unavailable'),
  ('c2', 'job two',   1, 'cron', '0 8 * * *', 'agent-1', '{}', 'failed', 3, unixepoch('now', '+1 hour') * 1000, 'scheduler unavailable'),
  ('c3', 'job three', 1, 'cron', '0 8 * * *', 'agent-1', '{}', 'error',  1, unixepoch('now', '+1 hour') * 1000, 'scheduler unavailable'),
  ('c4', 'job four',  1, 'cron', '0 6 * * *', 'agent-1', '{}', '',       0, unixepoch('now', '-1 hour') * 1000, '')`); err != nil {
		t.Fatalf("seed cron jobs: %v", err)
	}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	candidates, err := agency.NewSchedulerProvider(db.NewAgencyCandidateRepository(store)).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}

	if len(candidates) != 1 {
		t.Fatalf("candidates = %d, want exactly 1 triage action; per-job fan-out is the "+
			"unbounded-accumulation defect: %#v", len(candidates), candidates)
	}
	triage := candidates[0]
	if triage.ID != "scheduler-health-triage" {
		t.Errorf("candidate id = %q, want scheduler-health-triage", triage.ID)
	}
	// Nothing may push more work into a scheduler that cannot run what it already has.
	if triage.RequiresWrite || triage.ExternalEffect {
		t.Errorf("triage must be read-only while the scheduler is suspect: %#v", triage)
	}
}
