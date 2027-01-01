package agency

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/core"
)

type fakeBoundsStore struct {
	bounds []core.AgencyBound
	err    error
}

func (s fakeBoundsStore) ListBounds(context.Context) ([]core.AgencyBound, error) {
	return s.bounds, s.err
}

type countingProvider struct {
	calls *int
	fakeCandidateProvider
}

func (p countingProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	*p.calls++
	return p.fakeCandidateProvider.Candidates(ctx, cfg)
}

func boundsTestConfig() core.AgencyConfig {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	cfg.AutonomyLevel = core.AutonomyLevelAskForWrites
	return cfg
}

var readOnlyDiagnosis = CandidateAction{
	ID:           "candidate-diag",
	Summary:      "Inspect failed scheduler run",
	Scope:        "scheduler",
	ActionClass:  "diagnose",
	EvidenceRefs: []string{"cron_run:failed"},
}

// A saved questionnaire answer must govern the next evaluation cycle. Without this
// the dashboard saves bounds that no runtime path reads, and the operator is told
// "saved answers become enforced policy bounds" when they are not.
func TestServiceEvaluate_AppliesOperatorBounds(t *testing.T) {
	audit := &fakeAuditStore{}
	svc := NewService(boundsTestConfig(), audit, fakeCandidateProvider{candidates: []CandidateAction{readOnlyDiagnosis}})
	svc.SetBounds(fakeBoundsStore{bounds: []core.AgencyBound{
		{ScenarioID: "background_diagnosis", ActionClass: "diagnose", Posture: BoundPostureNever},
	}})

	results, err := svc.Evaluate(context.Background())
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if len(results) != 1 || results[0].Decision.Disposition != DispositionBlocked {
		t.Fatalf("results = %+v, want one blocked decision", results)
	}
	if audit.outcome[0] != "blocked" {
		t.Fatalf("audited outcome = %q, want blocked", audit.outcome[0])
	}
}

// A bounds read failure must stop the cycle. Classifying without the bounds would
// silently widen what the agent may do to the base policy.
func TestServiceEvaluate_BoundsReadFailureStopsTheCycle(t *testing.T) {
	audit := &fakeAuditStore{}
	svc := NewService(boundsTestConfig(), audit, fakeCandidateProvider{candidates: []CandidateAction{readOnlyDiagnosis}})
	svc.SetBounds(fakeBoundsStore{err: errors.New("disk I/O error")})

	results, err := svc.Evaluate(context.Background())
	if err == nil {
		t.Fatal("Evaluate succeeded with unreadable bounds")
	}
	if len(results) != 0 || len(audit.records) != 0 {
		t.Fatalf("classified %d candidates without bounds", len(audit.records))
	}
	if len(audit.evaluations) != 1 || audit.evaluations[0].Outcome != "bounds_error" {
		t.Fatalf("evaluation record = %+v, want one bounds_error", audit.evaluations)
	}
}

// The pause switch stops every unasked action before any provider runs, and the
// evaluation record says why the cycle did nothing.
func TestServiceEvaluate_PauseSkipsProvidersAndRecordsWhy(t *testing.T) {
	cfg := boundsTestConfig()
	cfg.Paused = true
	audit := &fakeAuditStore{}
	calls := 0
	svc := NewService(cfg, audit, countingProvider{calls: &calls, fakeCandidateProvider: fakeCandidateProvider{candidates: []CandidateAction{readOnlyDiagnosis}}})

	results, err := svc.Evaluate(context.Background())
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if calls != 0 || len(results) != 0 || len(audit.records) != 0 {
		t.Fatalf("paused cycle ran providers=%d results=%d decisions=%d", calls, len(results), len(audit.records))
	}
	if len(audit.evaluations) != 1 || audit.evaluations[0].Outcome != OutcomePaused {
		t.Fatalf("evaluation record = %+v, want one %q", audit.evaluations, OutcomePaused)
	}
}

// The safety-floor scenario governs candidates by their risk flags, not by an
// action class. Its "never" answer must block a financial candidate of any class.
func TestPolicy_SafetyFloorBoundNeverBlocksFlaggedCandidates(t *testing.T) {
	pol := NewPolicy(boundsTestConfig())
	never := []core.AgencyBound{{ScenarioID: "financial_or_sensitive", ActionClass: BoundClassSafetyFloor, Posture: BoundPostureNever}}

	flagged := readOnlyDiagnosis
	flagged.Financial = true
	if d := pol.ClassifyWithBounds(flagged, never); d.Disposition != DispositionBlocked {
		t.Fatalf("financial candidate under never bound = %q, want blocked", d.Disposition)
	}
	if d := pol.ClassifyWithBounds(readOnlyDiagnosis, never); d.Disposition != DispositionExecuteAllowed {
		t.Fatalf("unflagged candidate under safety-floor bound = %q, want execute_allowed", d.Disposition)
	}
}

// A candidate can match a class bound and the safety-floor bound at once. The strictest
// posture must win whatever the order of the bounds; the first draft returned at the
// first propose_only match and let a financial candidate skip the safety floor's never.
func TestPolicy_StrictestMatchingBoundWinsInAnyOrder(t *testing.T) {
	pol := NewPolicy(boundsTestConfig())
	flagged := readOnlyDiagnosis
	flagged.Financial = true
	classBound := core.AgencyBound{ScenarioID: "background_diagnosis", ActionClass: "diagnose", Posture: BoundPostureProposeOnly}
	floorBound := core.AgencyBound{ScenarioID: "financial_or_sensitive", ActionClass: BoundClassSafetyFloor, Posture: BoundPostureNever}
	for _, order := range [][]core.AgencyBound{{classBound, floorBound}, {floorBound, classBound}} {
		if d := pol.ClassifyWithBounds(flagged, order); d.Disposition != DispositionBlocked {
			t.Fatalf("order %s first: disposition = %q, want blocked", order[0].ScenarioID, d.Disposition)
		}
	}
}
