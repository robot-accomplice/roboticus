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
// D3 + D6: RecordDecision must persist the candidate risk flags AND the
// effective autonomy/agency levels in force at classification time, and read
// them back. This is the recorded RCA basis (Rule 14) for an autonomous action:
// "was this classified sensitive? what autonomy/agency level admitted it?"
// Before this change RecordDecision dropped the flags and levels (the levels
// were only inferable from the full config blob), so the test was RED.
func TestAgencyRepository_RecordDecision_PersistsBasis(t *testing.T) {
	store := testTempStore(t)
	repo := NewAgencyRepository(store)
	ctx := context.Background()

	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelProactive
	cfg.AutonomyLevel = core.AutonomyLevelAskForWrites

	id, err := repo.RecordDecision(ctx, agency.Decision{
		CandidateID: "candidate-basis",
		Summary:     "Write a catch-up note",
		Scope:       "tasks",
		ActionClass: "summarize",
		Disposition: agency.DispositionRequiresConfirmation,
		Reason:      "write or external-effect action requires confirmation",
		Basis: core.AgencyDecisionBasis{
			Flags: core.AgencyRiskFlags{
				RequiresWrite:    true,
				PrivacySensitive: true,
			},
			AutonomyLevel: core.AutonomyLevelAskForWrites,
			AgencyLevel:   core.AgencyLevelProactive,
		},
	}, cfg, "pending_confirmation")
	if err != nil {
		t.Fatalf("RecordDecision: %v", err)
	}

	records, err := repo.ListRecentDecisions(ctx, 10)
	if err != nil {
		t.Fatalf("ListRecentDecisions: %v", err)
	}
	if len(records) != 1 || records[0].ID != id {
		t.Fatalf("records = %#v, want one with id %q", records, id)
	}

	var basis core.AgencyDecisionBasis
	if err := json.Unmarshal([]byte(records[0].BasisJSON), &basis); err != nil {
		t.Fatalf("basis json %q: %v", records[0].BasisJSON, err)
	}
	if !basis.Flags.RequiresWrite || !basis.Flags.PrivacySensitive {
		t.Fatalf("persisted risk flags lost: %+v", basis.Flags)
	}
	if basis.Flags.Destructive || basis.Flags.Financial {
		t.Fatalf("persisted spurious risk flags: %+v", basis.Flags)
	}
	if basis.AutonomyLevel != core.AutonomyLevelAskForWrites {
		t.Fatalf("persisted autonomy level = %q, want %q", basis.AutonomyLevel, core.AutonomyLevelAskForWrites)
	}
	if basis.AgencyLevel != core.AgencyLevelProactive {
		t.Fatalf("persisted agency level = %q, want %q", basis.AgencyLevel, core.AgencyLevelProactive)
	}
}

// Additive-migration safety: an older agency_decisions row written before the
// basis_json column existed must still read back without error, with the basis
// COALESCEd to an empty object. Simulates the pre-existing-row case on a
// contended production DB where the column is added in place via
// ensureOptionalColumns.
func TestAgencyRepository_ListRecentDecisions_ReadsPreBasisRow(t *testing.T) {
	store := testTempStore(t)
	repo := NewAgencyRepository(store)
	ctx := context.Background()

	// Recreate the legacy table shape (no basis_json), insert a row, then run
	// the additive column reconciliation that production startup runs.
	for _, stmt := range []string{
		`ALTER TABLE agency_decisions RENAME TO agency_decisions_legacy`,
		`CREATE TABLE agency_decisions (
			id TEXT PRIMARY KEY,
			candidate_id TEXT NOT NULL,
			summary TEXT NOT NULL,
			scope TEXT NOT NULL,
			action_class TEXT NOT NULL,
			disposition TEXT NOT NULL,
			reason TEXT NOT NULL,
			evidence_json TEXT NOT NULL DEFAULT '[]',
			config_json TEXT NOT NULL DEFAULT '{}',
			outcome TEXT NOT NULL DEFAULT 'pending',
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`DROP TABLE agency_decisions_legacy`,
		`INSERT INTO agency_decisions (id, candidate_id, summary, scope, action_class, disposition, reason, outcome)
		 VALUES ('legacy-1', 'cand-legacy', 'old decision', 'memory', 'diagnose', 'execute_allowed', 'allowed', 'executed')`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("legacy setup stmt %q: %v", stmt, err)
		}
	}

	if exists, err := store.columnExists("agency_decisions", "basis_json"); err != nil {
		t.Fatalf("columnExists: %v", err)
	} else if exists {
		t.Fatal("precondition: legacy table should not have basis_json yet")
	}

	if err := store.ensureOptionalColumns(); err != nil {
		t.Fatalf("ensureOptionalColumns: %v", err)
	}

	records, err := repo.ListRecentDecisions(ctx, 10)
	if err != nil {
		t.Fatalf("ListRecentDecisions over migrated legacy row: %v", err)
	}
	if len(records) != 1 || records[0].ID != "legacy-1" {
		t.Fatalf("records = %#v, want one legacy row", records)
	}
	if records[0].BasisJSON != "{}" {
		t.Fatalf("legacy basis json = %q, want %q (default-filled)", records[0].BasisJSON, "{}")
	}
}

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
