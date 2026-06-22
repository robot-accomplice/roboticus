package agency_test

import (
	"context"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestRelationshipProvider_SurfacesDormantContactAsReadOnlyObservation(t *testing.T) {
	store := openAgencyProviderStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
INSERT INTO relationship_memory (id, entity_id, entity_name, trust_score, interaction_count, last_interaction)
VALUES ('rel-1', 'entity-1', 'Alex', 0.8, 12, datetime('now','-120 days'))`); err != nil {
		t.Fatalf("seed relationship_memory: %v", err)
	}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	cfg.AllowedScopes = append(cfg.AllowedScopes, "relationship")

	candidates, err := agency.NewRelationshipProvider(db.NewAgencyCandidateRepository(store)).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("candidates = %d, want 1: %#v", len(candidates), candidates)
	}
	c := candidates[0]
	if c.ID != "relationship-observe-rel-1" {
		t.Fatalf("candidate ID = %q", c.ID)
	}
	if c.Scope != "relationship" {
		t.Fatalf("scope = %q, want relationship", c.Scope)
	}
	// Read-only surfacing: the action class must be read-only AND have a real
	// executor, so the D4 gate does not degrade it to a propose-only stub for the
	// wrong reason. It must carry no write/external/sensitive intent.
	if !agency.IsReadOnlyActionClass(c.ActionClass) {
		t.Fatalf("action class %q must be read-only", c.ActionClass)
	}
	if !agency.HasExecutor(c.ActionClass) {
		t.Fatalf("action class %q must have an executor (not D4-degraded)", c.ActionClass)
	}
	if c.RequiresWrite || c.ExternalEffect || c.Destructive || c.CredentialSensitive || c.Financial || c.PrivacySensitive {
		t.Fatalf("dormant-contact surfacing must carry no write/external/sensitive risk flags: %#v", c)
	}
	if len(c.EvidenceRefs) == 0 {
		t.Fatalf("candidate must carry durable evidence")
	}
}

func TestRelationshipProvider_DisabledWhenRelationshipScopeNotAllowed(t *testing.T) {
	store := openAgencyProviderStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
INSERT INTO relationship_memory (id, entity_id, entity_name, trust_score, interaction_count, last_interaction)
VALUES ('rel-1', 'entity-1', 'Alex', 0.8, 12, datetime('now','-120 days'))`); err != nil {
		t.Fatalf("seed relationship_memory: %v", err)
	}

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	// DefaultConfig's AllowedScopes intentionally omits "relationship" (opt-in).

	candidates, err := agency.NewRelationshipProvider(db.NewAgencyCandidateRepository(store)).Candidates(ctx, cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("candidates = %d, want 0 when relationship scope is not allowed", len(candidates))
	}
}
