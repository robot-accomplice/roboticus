package agency_test

import (
	"context"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestInspirationProvider_SurfacesGroundedIdeasAsProposeOnly(t *testing.T) {
	store := openAgencyProviderStore(t)
	ctx := context.Background()

	repo := db.NewInspirationRepository(store)
	inserted, err := repo.InsertIdea(ctx, db.InspirationIdeaRow{
		ID:           "idea-1",
		Title:        "Book airport transfer",
		Rationale:    "Flight leaves Sunday 14:20 with no transfer recorded.",
		NextStep:     "Propose scheduling a taxi for 11:30 Sunday.",
		EvidenceRefs: []string{"semantic_memory:fact-1"},
		DedupHash:    "hash-1",
		Model:        "test-model",
	})
	if err != nil || !inserted {
		t.Fatalf("seed idea: inserted=%v err=%v", inserted, err)
	}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelProactive
	cfg.AutonomyLevel = core.AutonomyLevelAskForSensitive
	cfg.AllowedScopes = []string{"memory"}
	cfg.AllowedActionClasses = []string{"observe", "summarize", "diagnose", agency.ActionClassProposeIdea}

	provider := agency.NewInspirationProvider(repo, core.DefaultInspirationCandidates)
	candidates, err := provider.Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(candidates))
	}
	c := candidates[0]
	if c.ActionClass != agency.ActionClassProposeIdea {
		t.Fatalf("action class = %q, want %q", c.ActionClass, agency.ActionClassProposeIdea)
	}

	// Even at proactive level with propose_idea in AllowedActionClasses, Policy.Classify MUST
	// degrade executor-less propose_idea to propose_only so ideas are never executed unattended.
	decision := agency.NewPolicy(cfg).Classify(c)
	if decision.Disposition != agency.DispositionProposeOnly {
		t.Fatalf("disposition = %q, want %q (inspiration ideas must stay propose_only)", decision.Disposition, agency.DispositionProposeOnly)
	}
}
