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

// ── Candidate cooldown / attempt budget / parking (v1.1.1, H3a) ──────────────
//
// Recorded production basis (2026-06-11): 23,015 agency_decisions accumulated
// for one junk memory-diagnose candidate since 2026-05-29, and 1,226 duplicate
// decisions per scheduler-catchup candidate — the evaluation loop re-decided
// and re-executed every candidate every cycle with no memory of prior attempts.

type fakeHistoryAuditStore struct {
	fakeAuditStore
	decisionCounts map[string]int
	executedCounts map[string]int
	parkedAt       map[string]string // candidateID -> RFC3339; "" means not parked
}

func (s *fakeHistoryAuditStore) DecisionCount(ctx context.Context, candidateID string, sinceRFC3339 string) (int, error) {
	return s.decisionCounts[candidateID], nil
}

func (s *fakeHistoryAuditStore) ExecutedAttemptCount(ctx context.Context, candidateID string, sinceRFC3339 string) (int, error) {
	return s.executedCounts[candidateID], nil
}

func (s *fakeHistoryAuditStore) LastParkedAt(ctx context.Context, candidateID string) (string, bool, error) {
	at, ok := s.parkedAt[candidateID]
	return at, ok && at != "", nil
}

func budgetCfg() core.AgencyConfig {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelProactive
	cfg.AllowedScopes = []string{"memory"}
	cfg.AllowedActionClasses = []string{"diagnose"}
	return cfg
}

func diagCandidate(id string) CandidateAction {
	return CandidateAction{
		ID:                 id,
		Summary:            "Inspect unresolved question",
		Scope:              "memory",
		ActionClass:        "diagnose",
		MinimumAgencyLevel: core.AgencyLevelConservative,
		Risk:               "low",
	}
}

func TestServiceEvaluate_CooldownSkipsRecentlyDecidedCandidate(t *testing.T) {
	cfg := budgetCfg()
	audit := &fakeHistoryAuditStore{decisionCounts: map[string]int{"memory-diagnose-x": 1}}
	svc := NewService(cfg, audit, fakeCandidateProvider{candidates: []CandidateAction{diagCandidate("memory-diagnose-x")}})

	summary, err := svc.EvaluateDetailed(context.Background())
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(summary.Results) != 0 {
		t.Fatalf("recently-decided candidate must be skipped by cooldown, got %d results", len(summary.Results))
	}
	if len(audit.records) != 0 {
		t.Fatalf("cooldown skip must not record a new decision (audit bloat), got %d", len(audit.records))
	}
	if summary.Record.ProviderEvaluations[0].SkippedCooldown != 1 {
		t.Fatalf("SkippedCooldown = %d, want 1", summary.Record.ProviderEvaluations[0].SkippedCooldown)
	}
}

func TestServiceEvaluate_AttemptBudgetParksUnresolvableCandidate(t *testing.T) {
	cfg := budgetCfg()
	audit := &fakeHistoryAuditStore{executedCounts: map[string]int{"memory-diagnose-x": cfg.MaxCandidateAttempts}}
	svc := NewService(cfg, audit, fakeCandidateProvider{candidates: []CandidateAction{diagCandidate("memory-diagnose-x")}})

	summary, err := svc.EvaluateDetailed(context.Background())
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(summary.Results) != 1 || summary.Results[0].Outcome != "parked" {
		t.Fatalf("budget-exhausted candidate must yield exactly one parked result, got %#v", summary.Results)
	}
	if len(audit.outcome) != 1 || audit.outcome[0] != "parked" {
		t.Fatalf("parking must record one decision with outcome=parked, got %v", audit.outcome)
	}
	if !strings.Contains(audit.records[0].Reason, "attempt") {
		t.Fatalf("parked decision reason should explain the attempt budget, got %q", audit.records[0].Reason)
	}
	if summary.Record.ProviderEvaluations[0].Parked != 1 {
		t.Fatalf("Parked = %d, want 1", summary.Record.ProviderEvaluations[0].Parked)
	}
}

func TestServiceEvaluate_ParkedCandidateSkippedWithoutNewAudit(t *testing.T) {
	cfg := budgetCfg()
	audit := &fakeHistoryAuditStore{
		executedCounts: map[string]int{"memory-diagnose-x": cfg.MaxCandidateAttempts},
		parkedAt:       map[string]string{"memory-diagnose-x": "2099-01-01T00:00:00Z"},
	}
	svc := NewService(cfg, audit, fakeCandidateProvider{candidates: []CandidateAction{diagCandidate("memory-diagnose-x")}})

	summary, err := svc.EvaluateDetailed(context.Background())
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(summary.Results) != 0 {
		t.Fatalf("parked candidate inside the retry window must be skipped entirely, got %d results", len(summary.Results))
	}
	if len(audit.records) != 0 {
		t.Fatalf("parked skip must not record decisions (no repeat park spam), got %d", len(audit.records))
	}
	if summary.Record.ProviderEvaluations[0].SkippedParked != 1 {
		t.Fatalf("SkippedParked = %d, want 1", summary.Record.ProviderEvaluations[0].SkippedParked)
	}
}

func TestServiceEvaluate_BudgetDisabledKeepsLegacyBehavior(t *testing.T) {
	cfg := budgetCfg()
	cfg.MaxCandidateAttempts = 0
	cfg.DecisionCooldownMinutes = 0
	audit := &fakeHistoryAuditStore{
		decisionCounts: map[string]int{"memory-diagnose-x": 99},
		executedCounts: map[string]int{"memory-diagnose-x": 99},
	}
	svc := NewService(cfg, audit, fakeCandidateProvider{candidates: []CandidateAction{diagCandidate("memory-diagnose-x")}})

	summary, err := svc.EvaluateDetailed(context.Background())
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(summary.Results) != 1 || summary.Results[0].Outcome == "parked" {
		t.Fatalf("with budget disabled the candidate must be classified normally, got %#v", summary.Results)
	}
}

// TestServiceEvaluate_PerCycleCapBoundsAggregatedCandidates proves the global
// per-cycle cap is applied across providers after aggregation: when providers
// return more candidates than the cap, only the cap-many highest-ranked
// (collection-order, since each provider emits its rows pre-ranked) reach
// evaluation. Without the cap, up to ~60 mostly-churn candidates/tick would be
// classified and audited.
func TestServiceEvaluate_PerCycleCapBoundsAggregatedCandidates(t *testing.T) {
	cfg := budgetCfg()
	cfg.MaxCandidateAttempts = 0
	cfg.DecisionCooldownMinutes = 0
	cfg.ParkRetryAfterHours = 0

	total := core.AgencyMaxCandidatesPerCycle + 15
	candidates := make([]CandidateAction, 0, total)
	for i := 0; i < total; i++ {
		candidates = append(candidates, diagCandidate("memory-diagnose-"+itoaTest(i)))
	}

	audit := &fakeAuditStore{}
	svc := NewService(cfg, audit, fakeCandidateProvider{candidates: candidates})

	summary, err := svc.EvaluateDetailed(context.Background())
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(summary.Results) != core.AgencyMaxCandidatesPerCycle {
		t.Fatalf("aggregated candidates must be capped to %d, got %d", core.AgencyMaxCandidatesPerCycle, len(summary.Results))
	}
	// Highest-ranked (earliest in collection order) are kept.
	if summary.Results[0].Decision.CandidateID != "memory-diagnose-0" {
		t.Fatalf("cap must keep the highest-ranked candidates, first = %q", summary.Results[0].Decision.CandidateID)
	}
}

func TestServiceEvaluate_MaxDiagnoseAttemptsParksReadOnlyCandidateEarlier(t *testing.T) {
	cfg := budgetCfg()
	cfg.MaxCandidateAttempts = 5
	cfg.MaxDiagnoseAttempts = 1
	audit := &fakeHistoryAuditStore{executedCounts: map[string]int{"memory-diagnose-ro": 1}}
	svc := NewService(cfg, audit, fakeCandidateProvider{candidates: []CandidateAction{diagCandidate("memory-diagnose-ro")}})

	summary, err := svc.EvaluateDetailed(context.Background())
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if len(summary.Results) != 1 || summary.Results[0].Outcome != OutcomeParked {
		t.Fatalf("read-only diagnose candidate with 1 attempt should park under MaxDiagnoseAttempts=1, got %#v", summary.Results)
	}
}

func itoaTest(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(b[pos:])
}
