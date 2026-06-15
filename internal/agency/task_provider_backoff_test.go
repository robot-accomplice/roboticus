package agency_test

import (
	"context"
	"fmt"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// The runaway re-discovery loop: a high-priority pending task was re-selected on
// every tick. The provider now backs off — a recently-delegated task is excluded
// for a cooldown, and a task delegated too many times is dropped entirely.
func TestTaskProvider_BacksOffRecentlyDelegatedAndOverChurnedTasks(t *testing.T) {
	store := openAgencyProviderStore(t)
	ctx := context.Background()
	mustExec := func(q string, args ...any) {
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	// Record an agency delegation for a candidate at a given age.
	delegate := func(id, candidateID, ageModifier string) {
		mustExec(`INSERT INTO agency_decisions
		  (id, candidate_id, summary, scope, action_class, disposition, reason, evidence_json, config_json, outcome, created_at)
		  VALUES (?, ?, 'summarize', 'tasks', 'summarize', 'execute_allowed', 'test', '[]', '{}', 'delegated', datetime('now', ?))`,
			id, candidateID, ageModifier)
	}

	mustExec(`INSERT INTO tasks (id,title,description,status,priority,source,updated_at) VALUES
	  ('t-cooldown','Recently delegated','', 'pending', 95, 'revenue_settlement', datetime('now')),
	  ('t-churned','Over-delegated','', 'pending', 95, 'revenue_settlement', datetime('now')),
	  ('t-eligible','Eligible again','', 'pending', 95, 'revenue_settlement', datetime('now'))`)

	// t-cooldown: delegated 1h ago — inside the 6h cooldown → excluded.
	delegate("d1", "task-summarize-t-cooldown", "-1 hours")

	// t-churned: 12 delegations (>= cap), all old → excluded by max-delegations.
	for i := 0; i < 12; i++ {
		delegate(fmt.Sprintf("c%d", i), "task-summarize-t-churned", "-3 days")
	}

	// t-eligible: one OLD delegation (beyond cooldown), few attempts → still eligible.
	delegate("e1", "task-summarize-t-eligible", "-2 days")

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	candidates, err := agency.NewTaskProvider(db.NewAgencyCandidateRepository(store)).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}

	got := map[string]bool{}
	for _, c := range candidates {
		got[c.ID] = true
	}
	if got["task-summarize-t-cooldown"] {
		t.Errorf("recently-delegated task must be excluded by the cooldown")
	}
	if got["task-summarize-t-churned"] {
		t.Errorf("over-delegated task must be excluded by the max-delegations cap")
	}
	if !got["task-summarize-t-eligible"] {
		t.Errorf("task past cooldown with few attempts must remain eligible: %#v", candidates)
	}
}
