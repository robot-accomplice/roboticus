package agency_test

import (
	"context"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestMemoryProvider_CandidatesFromExecutiveAndHighImportanceMemory(t *testing.T) {
	store := openAgencyProviderStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
INSERT INTO sessions (id, agent_id, scope_key) VALUES
  ('session-1', 'default', 'test-1'),
  ('session-2', 'default', 'test-2')`); err != nil {
		t.Fatalf("seed sessions: %v", err)
	}
	if _, err := store.ExecContext(ctx, `
INSERT INTO working_memory (id, session_id, entry_type, content, importance, task_id, created_at)
VALUES
  ('mem-question', 'session-1', 'unresolved_question', 'Which route still needs evidence?', 8, 'task-1', datetime('now')),
  ('mem-plan', 'session-1', 'plan', 'Finish release validation', 6, 'task-1', datetime('now')),
  ('mem-stale', 'session-2', 'note', 'High importance stale note', 9, '', datetime('now', '-2 days')),
  ('mem-low', 'session-2', 'note', 'Low importance note', 2, '', datetime('now', '-2 days'))`); err != nil {
		t.Fatalf("seed memory: %v", err)
	}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	candidates, err := agency.NewMemoryProvider(db.NewAgencyCandidateRepository(store)).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 3 {
		t.Fatalf("candidates = %d, want 3: %#v", len(candidates), candidates)
	}
	if candidates[0].ID != "memory-diagnose-mem-question" || candidates[0].ActionClass != "diagnose" {
		t.Fatalf("unresolved question should be first diagnostic candidate: %#v", candidates[0])
	}
	if candidates[0].MinimumAgencyLevel != core.AgencyLevelConservative {
		t.Fatalf("unresolved question minimum level = %q", candidates[0].MinimumAgencyLevel)
	}
	if candidates[1].ID != "memory-summarize-mem-plan" {
		t.Fatalf("plan candidate = %#v", candidates[1])
	}
	if candidates[2].ID != "memory-summarize-mem-stale" {
		t.Fatalf("stale high-importance candidate = %#v", candidates[2])
	}
}

func TestMemoryProvider_DisabledWhenMemoryScopeNotAllowed(t *testing.T) {
	store := openAgencyProviderStore(t)
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	cfg.AllowedScopes = []string{"scheduler", "tasks"}

	candidates, err := agency.NewMemoryProvider(db.NewAgencyCandidateRepository(store)).Candidates(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("candidates = %d, want 0", len(candidates))
	}
}
