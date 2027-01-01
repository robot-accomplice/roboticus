package agency_test

import (
	"context"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestTaskProvider_CandidatesFromBlockedStaleAndPriorityTasks(t *testing.T) {
	store := openAgencyProviderStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
INSERT INTO tasks (id, title, description, status, priority, source, updated_at)
VALUES
  ('task-blocked', 'Repair cron delivery', 'delivery target missing', 'blocked', 5, 'scheduler', datetime('now')),
  ('task-stale', 'Review agency docs', '', 'pending', 3, 'docs', datetime('now', '-2 days')),
  ('task-priority', 'Prepare release notes', '', 'in_progress', 9, 'release', datetime('now')),
  ('task-done', 'Completed item', '', 'done', 10, 'release', datetime('now'))`); err != nil {
		t.Fatalf("seed tasks: %v", err)
	}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	candidates, err := agency.NewTaskProvider(db.NewAgencyCandidateRepository(store)).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 3 {
		t.Fatalf("candidates = %d, want 3: %#v", len(candidates), candidates)
	}

	if candidates[0].ID != "task-diagnose-task-blocked" || candidates[0].ActionClass != "diagnose" {
		t.Fatalf("blocked task should be first diagnostic candidate: %#v", candidates[0])
	}
	foundStale := false
	foundPriority := false
	for _, candidate := range candidates {
		if candidate.ID == "task-summarize-task-stale" {
			foundStale = true
		}
		if candidate.ID == "task-summarize-task-priority" {
			foundPriority = true
		}
	}
	if !foundStale || !foundPriority {
		t.Fatalf("expected stale and high-priority summarize candidates: %#v", candidates)
	}
}

func TestTaskProvider_DisabledWhenTaskScopeNotAllowed(t *testing.T) {
	store := openAgencyProviderStore(t)
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	cfg.AllowedScopes = []string{"scheduler"}

	candidates, err := agency.NewTaskProvider(db.NewAgencyCandidateRepository(store)).Candidates(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("candidates = %d, want 0", len(candidates))
	}
}

func openAgencyProviderStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
