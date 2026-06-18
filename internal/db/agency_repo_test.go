package db

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
)

func TestAgencyRepository_RecordAndListDecision(t *testing.T) {
	store := testTempStore(t)
	repo := NewAgencyRepository(store)
	ctx := context.Background()

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced

	id, err := repo.RecordDecision(ctx, agency.Decision{
		CandidateID:  "candidate-1",
		Summary:      "Inspect missed scheduler jobs",
		Scope:        "scheduler",
		ActionClass:  "diagnose",
		Disposition:  agency.DispositionRequiresConfirmation,
		Reason:       "autonomy level requires confirmation",
		EvidenceRefs: []string{"cron_run:daily_security_briefing"},
	}, cfg, "pending_confirmation")
	if err != nil {
		t.Fatalf("RecordDecision: %v", err)
	}
	if id == "" {
		t.Fatal("RecordDecision returned empty id")
	}

	records, err := repo.ListRecentDecisions(ctx, 10)
	if err != nil {
		t.Fatalf("ListRecentDecisions: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	record := records[0]
	if record.ID != id {
		t.Fatalf("record id = %q, want %q", record.ID, id)
	}
	if record.Disposition != agency.DispositionRequiresConfirmation {
		t.Fatalf("disposition = %q", record.Disposition)
	}
	if record.Outcome != "pending_confirmation" {
		t.Fatalf("outcome = %q", record.Outcome)
	}
	if err := repo.UpdateDecisionOutcome(ctx, id, "executed"); err != nil {
		t.Fatalf("UpdateDecisionOutcome: %v", err)
	}
	records, err = repo.ListRecentDecisions(ctx, 10)
	if err != nil {
		t.Fatalf("ListRecentDecisions after outcome update: %v", err)
	}
	if records[0].Outcome != "executed" {
		t.Fatalf("updated outcome = %q, want executed", records[0].Outcome)
	}

	var evidence []string
	if err := json.Unmarshal([]byte(record.EvidenceJSON), &evidence); err != nil {
		t.Fatalf("evidence json: %v", err)
	}
	if len(evidence) != 1 || evidence[0] != "cron_run:daily_security_briefing" {
		t.Fatalf("evidence = %#v", evidence)
	}

	var storedCfg core.AgencyConfig
	if err := json.Unmarshal([]byte(record.ConfigJSON), &storedCfg); err != nil {
		t.Fatalf("config json: %v", err)
	}
	if storedCfg.AgencyLevel != core.AgencyLevelBalanced {
		t.Fatalf("stored agency level = %q", storedCfg.AgencyLevel)
	}
}

// A candidate that fails deterministically every tick records
// outcome='execution_failed'. Those failures MUST count toward the
// executed-attempt budget so the park gate eventually stops re-executing (and
// re-billing) a doomed candidate — the failure-branch re-arm of the v1.1.1
// runaway. Transient capacity backpressure (execution_deferred_capacity) is NOT
// a candidate fault and must NOT count.
func TestAgencyRepository_ExecutedAttemptCount_CountsFailures(t *testing.T) {
	store := testTempStore(t)
	repo := NewAgencyRepository(store)
	ctx := context.Background()

	cfg := core.DefaultConfig().Agency
	record := func(outcome string) {
		if _, err := repo.RecordDecision(ctx, agency.Decision{
			CandidateID: "cand-fail",
			Summary:     "doomed candidate",
			Scope:       "memory",
			ActionClass: "diagnose",
			Disposition: agency.DispositionExecuteAllowed,
		}, cfg, outcome); err != nil {
			t.Fatalf("RecordDecision(%q): %v", outcome, err)
		}
	}

	record("executed")
	record("execution_failed")
	record("execution_failed")
	record("execution_deferred_capacity") // transient backpressure: must NOT count
	record("execution_skipped_no_runner") // env/config condition: must NOT count

	n, err := repo.ExecutedAttemptCount(ctx, "cand-fail", "1970-01-01 00:00:00")
	if err != nil {
		t.Fatalf("ExecutedAttemptCount: %v", err)
	}
	if n != 3 {
		t.Fatalf("ExecutedAttemptCount = %d, want 3 (1 executed + 2 execution_failed; deferred_capacity and skipped_no_runner excluded)", n)
	}
}

func TestAgencyRepository_RecordAndReadLatestEvaluation(t *testing.T) {
	store := testTempStore(t)
	repo := NewAgencyRepository(store)
	ctx := context.Background()

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive

	id, err := repo.RecordEvaluation(ctx, agency.EvaluationRecord{
		ProviderEvaluations: []agency.ProviderEvaluation{
			{Provider: "scheduler", CandidatesDiscovered: 0, CandidatesIncluded: 0},
			{Provider: "memory", CandidatesDiscovered: 1, CandidatesIncluded: 1},
		},
		CandidateCount: 1,
		ProviderCount:  2,
		ExecuteAllowed: 1,
		Outcome:        "candidates_found",
	}, cfg)
	if err != nil {
		t.Fatalf("RecordEvaluation: %v", err)
	}
	if id == "" {
		t.Fatal("RecordEvaluation returned empty id")
	}

	record, ok, err := repo.LatestEvaluation(ctx)
	if err != nil {
		t.Fatalf("LatestEvaluation: %v", err)
	}
	if !ok {
		t.Fatal("expected latest evaluation")
	}
	if record.ID != id {
		t.Fatalf("record id = %q, want %q", record.ID, id)
	}
	if record.CandidateCount != 1 || record.ProviderCount != 2 || record.ExecuteAllowed != 1 {
		t.Fatalf("record counts = %#v", record)
	}

	var providers []agency.ProviderEvaluation
	if err := json.Unmarshal([]byte(record.ProvidersJSON), &providers); err != nil {
		t.Fatalf("providers json: %v", err)
	}
	if len(providers) != 2 || providers[1].Provider != "memory" {
		t.Fatalf("providers = %#v", providers)
	}
}
