package agency

import (
	"context"
	"errors"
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
	records []Decision
	outcome []string
}

func (s *fakeAuditStore) RecordDecision(ctx context.Context, decision Decision, cfg core.AgencyConfig, outcome string) (string, error) {
	s.records = append(s.records, decision)
	s.outcome = append(s.outcome, outcome)
	return "audit-id", nil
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
