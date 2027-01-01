package agencystate

import (
	"context"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestBuildSnapshot_IncludesConfigAndAuditState(t *testing.T) {
	store := openStateStore(t)
	ctx := context.Background()
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.AgencyLevel = core.AgencyLevelBalanced
	cfg.Agency.AutonomyLevel = core.AutonomyLevelAskForWrites

	repo := db.NewAgencyRepository(store)
	if _, err := repo.RecordDecision(ctx, agency.Decision{
		CandidateID: "candidate-1",
		Summary:     "Inspect failed scheduler run",
		Scope:       "scheduler",
		ActionClass: "diagnose",
		Disposition: agency.DispositionExecuteAllowed,
		Reason:      "read-only action is allowed",
	}, cfg.Agency, "ready_to_execute"); err != nil {
		t.Fatalf("record decision: %v", err)
	}
	if _, err := repo.RecordDecision(ctx, agency.Decision{
		CandidateID: "candidate-2",
		Summary:     "Queue missed scheduler run",
		Scope:       "scheduler",
		ActionClass: "queue_scheduler_job",
		Disposition: agency.DispositionRequiresConfirmation,
		Reason:      "write action requires confirmation",
	}, cfg.Agency, "pending_confirmation"); err != nil {
		t.Fatalf("record second decision: %v", err)
	}
	if _, err := repo.RecordEvaluation(ctx, agency.EvaluationRecord{
		ProviderEvaluations: []agency.ProviderEvaluation{
			{Provider: "scheduler", CandidatesDiscovered: 1, CandidatesIncluded: 1},
			{Provider: "memory", CandidatesDiscovered: 1, CandidatesIncluded: 1},
		},
		CandidateCount:       2,
		ProviderCount:        2,
		ExecuteAllowed:       1,
		RequiresConfirmation: 1,
		Outcome:              "candidates_found",
	}, cfg.Agency); err != nil {
		t.Fatalf("record evaluation: %v", err)
	}

	snap, err := BuildSnapshot(ctx, store, &cfg)
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	if !snap.Enabled {
		t.Fatal("snapshot should report agency enabled")
	}
	if snap.AgencyLevel != core.AgencyLevelBalanced {
		t.Fatalf("agency level = %q", snap.AgencyLevel)
	}
	if snap.AutonomyLevel != core.AutonomyLevelAskForWrites {
		t.Fatalf("autonomy level = %q", snap.AutonomyLevel)
	}
	if len(snap.RecentDecisions) != 2 {
		t.Fatalf("recent decisions = %d, want 2", len(snap.RecentDecisions))
	}
	if snap.DispositionCounts[agency.DispositionExecuteAllowed] != 1 {
		t.Fatalf("execute_allowed count = %d", snap.DispositionCounts[agency.DispositionExecuteAllowed])
	}
	if snap.DispositionCounts[agency.DispositionRequiresConfirmation] != 1 {
		t.Fatalf("requires_confirmation count = %d", snap.DispositionCounts[agency.DispositionRequiresConfirmation])
	}
	if snap.LastEvaluation == nil {
		t.Fatal("snapshot should include latest evaluation")
	}
	if snap.LastEvaluation.CandidateCount != 2 {
		t.Fatalf("last evaluation candidate count = %d, want 2", snap.LastEvaluation.CandidateCount)
	}
	if len(snap.LastEvaluation.Providers) != 2 {
		t.Fatalf("last evaluation providers = %d, want 2", len(snap.LastEvaluation.Providers))
	}
}

func TestBuildSnapshot_NilStoreReturnsConfigOnly(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	snap, err := BuildSnapshot(context.Background(), nil, &cfg)
	if err != nil {
		t.Fatalf("BuildSnapshot: %v", err)
	}
	if !snap.Enabled {
		t.Fatal("snapshot should include config even without store")
	}
	if len(snap.RecentDecisions) != 0 {
		t.Fatalf("recent decisions = %d, want 0", len(snap.RecentDecisions))
	}
}

func openStateStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
