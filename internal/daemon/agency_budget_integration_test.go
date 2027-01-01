package daemon

import (
	"context"
	"fmt"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

type drillProvider struct{ candidate agency.CandidateAction }

func (p drillProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]agency.CandidateAction, error) {
	return []agency.CandidateAction{p.candidate}, nil
}

// TestAgencyBudget_RealStoreParksExhaustedCandidate is the integration drill
// for the v1.1.1 runaway-loop fix, seeded with the recorded production
// pathology (2026-06-11: one junk unresolved-question candidate executed every
// cadence tick — 23,015 audit decisions — with no memory of prior attempts).
// It runs the REAL agency repository against a real store: an exhausted
// candidate is parked exactly once, and subsequent evaluations skip it
// silently (no audit growth).
func TestAgencyBudget_RealStoreParksExhaustedCandidate(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	for i := 0; i < core.DefaultAgencyMaxCandidateAttempts; i++ {
		if _, err := store.ExecContext(ctx, `
INSERT INTO agency_decisions (id, candidate_id, summary, scope, action_class, disposition, reason, outcome, created_at)
VALUES (?, 'memory-diagnose-drill', 'inspect', 'memory', 'diagnose', 'execute_allowed', 'r', 'executed', datetime('now','-1 hour'))`,
			fmt.Sprintf("drill-%d", i)); err != nil {
			t.Fatalf("seed executed decisions: %v", err)
		}
	}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelProactive
	cfg.DecisionCooldownMinutes = 0 // isolate the budget leg
	candidate := agency.CandidateAction{
		ID:                 "memory-diagnose-drill",
		Summary:            "Inspect unresolved question",
		Scope:              "memory",
		ActionClass:        "diagnose",
		MinimumAgencyLevel: core.AgencyLevelConservative,
		Risk:               "low",
		EvidenceRefs:       []string{"working_memory:drill"},
	}
	svc := agency.NewService(cfg, db.NewAgencyRepository(store), drillProvider{candidate: candidate})

	// First evaluation: parks, recording exactly one parked decision.
	results, err := svc.Evaluate(ctx)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(results) != 1 || results[0].Outcome != agency.OutcomeParked {
		t.Fatalf("exhausted candidate must park, got %#v", results)
	}

	var parked int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agency_decisions WHERE candidate_id='memory-diagnose-drill' AND outcome='parked'`).Scan(&parked); err != nil {
		t.Fatalf("count parked: %v", err)
	}
	if parked != 1 {
		t.Fatalf("parked markers = %d, want 1", parked)
	}

	// Second evaluation: silently skipped — zero audit growth (the recorded
	// pathology was unbounded growth here).
	var before int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM agency_decisions`).Scan(&before)
	results, err = svc.Evaluate(ctx)
	if err != nil {
		t.Fatalf("evaluate 2: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("parked candidate must be skipped, got %#v", results)
	}
	var after int
	_ = store.QueryRowContext(ctx, `SELECT COUNT(*) FROM agency_decisions`).Scan(&after)
	if after != before {
		t.Fatalf("audit rows grew %d -> %d on a parked skip", before, after)
	}
}
