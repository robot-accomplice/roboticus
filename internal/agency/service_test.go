package agency

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
)

type fakeCandidateProvider struct {
	candidates []CandidateAction
	err        error
}

func (p fakeCandidateProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	return p.candidates, p.err
}

type fakeAuditStore struct {
	records     []Decision
	outcome     []string
	evaluations []EvaluationRecord
}

func (s *fakeAuditStore) RecordDecision(ctx context.Context, decision Decision, cfg core.AgencyConfig, outcome string) (string, error) {
	s.records = append(s.records, decision)
	s.outcome = append(s.outcome, outcome)
	return "audit-id", nil
}

func (s *fakeAuditStore) RecordEvaluation(ctx context.Context, evaluation EvaluationRecord, cfg core.AgencyConfig) (string, error) {
	s.evaluations = append(s.evaluations, evaluation)
	return "evaluation-id", nil
}

func TestServiceEvaluate_ClassifiesAndAuditsCandidates(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	cfg.AutonomyLevel = core.AutonomyLevelAskForWrites

	audit := &fakeAuditStore{}
	service := NewService(cfg, audit, fakeCandidateProvider{candidates: []CandidateAction{
		{
			ID:           "candidate-1",
			Summary:      "Inspect failed scheduler run",
			Scope:        "scheduler",
			ActionClass:  "diagnose",
			EvidenceRefs: []string{"cron_run:failed"},
		},
		{
			ID:            "candidate-2",
			Summary:       "Write follow-up summary",
			Scope:         "tasks",
			ActionClass:   "summarize",
			EvidenceRefs:  []string{"task:follow-up"},
			RequiresWrite: true,
		},
	}})

	results, err := service.Evaluate(context.Background())
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	if results[0].Decision.Disposition != DispositionExecuteAllowed {
		t.Fatalf("first disposition = %q", results[0].Decision.Disposition)
	}
	if results[0].Outcome != "ready_to_execute" {
		t.Fatalf("first outcome = %q", results[0].Outcome)
	}
	if results[1].Decision.Disposition != DispositionRequiresConfirmation {
		t.Fatalf("second disposition = %q", results[1].Decision.Disposition)
	}
	if results[1].Outcome != "pending_confirmation" {
		t.Fatalf("second outcome = %q", results[1].Outcome)
	}
	if len(audit.records) != 2 {
		t.Fatalf("audit records = %d, want 2", len(audit.records))
	}
	if len(audit.evaluations) != 1 {
		t.Fatalf("evaluation records = %d, want 1", len(audit.evaluations))
	}
	if audit.evaluations[0].CandidateCount != 2 || audit.evaluations[0].Outcome != "candidates_found" {
		t.Fatalf("evaluation record = %#v", audit.evaluations[0])
	}
}

func TestServiceEvaluate_ProviderErrorStopsEvaluation(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelConservative
	wantErr := errors.New("provider failed")

	service := NewService(cfg, nil, fakeCandidateProvider{err: wantErr})
	results, err := service.Evaluate(context.Background())
	if !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
	if len(results) != 0 {
		t.Fatalf("results = %d, want 0", len(results))
	}
}

func TestServiceEvaluateDetailed_AuditsZeroCandidateEvaluations(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive

	audit := &fakeAuditStore{}
	summary, err := NewService(cfg, audit, fakeCandidateProvider{}).EvaluateDetailed(context.Background())
	if err != nil {
		t.Fatalf("EvaluateDetailed: %v", err)
	}
	if len(summary.Results) != 0 {
		t.Fatalf("results = %d, want 0", len(summary.Results))
	}
	if summary.Record.Outcome != "no_candidates" {
		t.Fatalf("outcome = %q, want no_candidates", summary.Record.Outcome)
	}
	if len(audit.evaluations) != 1 {
		t.Fatalf("evaluation records = %d, want 1", len(audit.evaluations))
	}
	if audit.evaluations[0].CandidateCount != 0 {
		t.Fatalf("candidate count = %d, want 0", audit.evaluations[0].CandidateCount)
	}
}

func TestServiceEvaluate_AgencyLevelChangesCandidateDiscoveryBreadth(t *testing.T) {
	base := core.DefaultConfig().Agency
	base.Enabled = true
	base.AutonomyLevel = core.AutonomyLevelAskForWrites
	base.AllowedActionClasses = append(base.AllowedActionClasses, "queue_scheduler_job")
	candidates := []CandidateAction{
		{
			ID:                 "blocked-task",
			Summary:            "Diagnose blocked task",
			Scope:              "tasks",
			ActionClass:        "diagnose",
			MinimumAgencyLevel: core.AgencyLevelConservative,
			EvidenceRefs:       []string{"task:blocked"},
		},
		{
			ID:                 "missed-job",
			Summary:            "Queue missed scheduler job",
			Scope:              "scheduler",
			ActionClass:        "queue_scheduler_job",
			MinimumAgencyLevel: core.AgencyLevelBalanced,
			EvidenceRefs:       []string{"cron_job:missed"},
			RequiresWrite:      true,
			ExternalEffect:     true,
		},
		{
			ID:                 "maintenance",
			Summary:            "Inspect stale maintenance signal",
			Scope:              "memory",
			ActionClass:        "observe",
			MinimumAgencyLevel: core.AgencyLevelProactive,
			EvidenceRefs:       []string{"workspace:stale"},
		},
		{
			ID:                 "broad-scan",
			Summary:            "Scan broad allowed scopes",
			Scope:              "memory",
			ActionClass:        "observe",
			MinimumAgencyLevel: core.AgencyLevelAggressive,
			EvidenceRefs:       []string{"scope:allowed"},
		},
	}

	tests := []struct {
		level string
		want  []string
	}{
		{core.AgencyLevelDisabled, nil},
		{core.AgencyLevelConservative, []string{"blocked-task"}},
		{core.AgencyLevelBalanced, []string{"blocked-task", "missed-job"}},
		{core.AgencyLevelProactive, []string{"blocked-task", "missed-job", "maintenance"}},
		{core.AgencyLevelAggressive, []string{"blocked-task", "missed-job", "maintenance", "broad-scan"}},
	}
	for _, tt := range tests {
		cfg := base
		cfg.AgencyLevel = tt.level
		audit := &fakeAuditStore{}
		results, err := NewService(cfg, audit, fakeCandidateProvider{candidates: candidates}).Evaluate(context.Background())
		if err != nil {
			t.Fatalf("%s Evaluate: %v", tt.level, err)
		}
		if got := candidateIDs(results); strings.Join(got, ",") != strings.Join(tt.want, ",") {
			t.Fatalf("%s candidate ids = %v, want %v", tt.level, got, tt.want)
		}
		if len(audit.records) != len(tt.want) {
			t.Fatalf("%s audit records = %d, want %d", tt.level, len(audit.records), len(tt.want))
		}
	}
}

func candidateIDs(results []EvaluationResult) []string {
	ids := make([]string, 0, len(results))
	for _, result := range results {
		ids = append(ids, result.Decision.CandidateID)
	}
	return ids
}
