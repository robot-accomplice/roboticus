package agency

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
)

// CandidateProvider supplies evidence-backed proactive work candidates from a
// single runtime-owned state surface such as scheduler, tasks, or memory.
type CandidateProvider interface {
	Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error)
}

// AuditStore persists agency decisions. It is intentionally narrow so the
// runtime service owns agency semantics without depending on a concrete DB.
type AuditStore interface {
	RecordDecision(ctx context.Context, decision Decision, cfg core.AgencyConfig, outcome string) (string, error)
}

type EvaluationAuditStore interface {
	RecordEvaluation(ctx context.Context, evaluation EvaluationRecord, cfg core.AgencyConfig) (string, error)
}

// DecisionHistoryStore lets the service consult prior decisions for a
// candidate so evaluation has memory: a candidate is not re-decided inside the
// cooldown window, and one that has burned its executed-attempt budget without
// resolution is PARKED instead of being re-investigated forever. Timestamps
// are exchanged as stored datetime strings (SQLite format or RFC3339).
type DecisionHistoryStore interface {
	DecisionCount(ctx context.Context, candidateID string, since string) (int, error)
	ExecutedAttemptCount(ctx context.Context, candidateID string, since string) (int, error)
	LastParkedAt(ctx context.Context, candidateID string) (string, bool, error)
}

// OutcomeParked marks a decision recorded when the attempt budget parks a
// candidate. The daemon notifies the operator once per parking event; parked
// candidates are skipped silently until the retry horizon passes.
const OutcomeParked = "parked"

const storedTimeLayout = "2006-01-02 15:04:05"

func formatStoredTime(t time.Time) string { return t.UTC().Format(storedTimeLayout) }

func parseStoredTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	for _, layout := range []string{storedTimeLayout, time.RFC3339, "2006-01-02T15:04:05.999-07:00"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

type EvaluationResult struct {
	Decision Decision `json:"decision"`
	AuditID  string   `json:"audit_id"`
	Outcome  string   `json:"outcome"`
}

type ProviderEvaluation = core.AgencyProviderEvaluation

type EvaluationRecord = core.AgencyEvaluationRecord

// BoundsStore supplies the operator-defined agency bounds (Dreaming Phase 3 item 4).
// The service reads them on every evaluation, so a saved questionnaire answer
// applies at the next cycle without a restart.
type BoundsStore interface {
	ListBounds(ctx context.Context) ([]core.AgencyBound, error)
}

type Service struct {
	cfg       core.AgencyConfig
	providers []CandidateProvider
	audit     AuditStore
	bounds    BoundsStore
	policy    Policy
	now       func() time.Time
}

// SetBounds attaches the store of operator-defined bounds. Without it, only the
// base policy and the safety floors apply.
func (s *Service) SetBounds(bounds BoundsStore) { s.bounds = bounds }

// OutcomePaused marks an evaluation that the operator pause switch stopped
// before any provider ran.
const OutcomePaused = "paused"

func NewService(cfg core.AgencyConfig, audit AuditStore, providers ...CandidateProvider) *Service {
	return &Service{
		cfg:       cfg,
		providers: providers,
		audit:     audit,
		policy:    NewPolicy(cfg),
		now:       time.Now,
	}
}

func (s *Service) Evaluate(ctx context.Context) ([]EvaluationResult, error) {
	evaluation, err := s.EvaluateDetailed(ctx)
	return evaluation.Results, err
}

type EvaluationSummary struct {
	Results []EvaluationResult `json:"results"`
	Record  EvaluationRecord   `json:"record"`
	AuditID string             `json:"audit_id"`
}

func (s *Service) EvaluateDetailed(ctx context.Context) (EvaluationSummary, error) {
	if s == nil {
		return EvaluationSummary{}, errors.New("agency service is nil")
	}
	var summary EvaluationSummary
	if s.cfg.Paused {
		summary.Record.Outcome = OutcomePaused
		return summary, s.recordEvaluation(ctx, &summary)
	}
	var bounds []core.AgencyBound
	if s.bounds != nil {
		loaded, err := s.bounds.ListBounds(ctx)
		if err != nil {
			summary.Record.Error = err.Error()
			summary.Record.Outcome = "bounds_error"
			_ = s.recordEvaluation(ctx, &summary)
			return summary, fmt.Errorf("agency bounds: %w", err)
		}
		bounds = loaded
	}

	// Phase 1: collect agency-level-passing candidates across all providers,
	// preserving provider + intra-provider rank order. Per-provider discovery and
	// agency-level-skip stats are recorded here so the cap below trims a single
	// ranked aggregate instead of letting each provider's limit stack into a
	// per-tick flood (~60 candidates with 3 providers — mostly churn).
	// providerIndex keys back into summary.Record.ProviderEvaluations once that
	// slice is final, so the gate loop never holds a pointer into a slice that
	// later appends could reallocate.
	type rankedCandidate struct {
		candidate     CandidateAction
		providerIndex int
	}
	var aggregated []rankedCandidate
	for _, provider := range s.providers {
		if provider == nil {
			continue
		}
		summary.Record.ProviderEvaluations = append(summary.Record.ProviderEvaluations, ProviderEvaluation{Provider: providerName(provider)})
		providerIndex := len(summary.Record.ProviderEvaluations) - 1
		providerEval := &summary.Record.ProviderEvaluations[providerIndex]
		candidates, err := provider.Candidates(ctx, s.cfg)
		if err != nil {
			summary.Record.ProviderCount = len(summary.Record.ProviderEvaluations)
			summary.Record.CandidateCount = len(summary.Results)
			summary.Record.Error = err.Error()
			summary.Record.Outcome = "provider_error"
			_ = s.recordEvaluation(ctx, &summary)
			return summary, err
		}
		providerEval.CandidatesDiscovered = len(candidates)
		for _, candidate := range candidates {
			if !agencyLevelAllows(s.cfg.AgencyLevel, candidate.MinimumAgencyLevel) {
				providerEval.SkippedByAgencyLevel++
				continue
			}
			aggregated = append(aggregated, rankedCandidate{candidate: candidate, providerIndex: providerIndex})
		}
	}

	// Per-cycle cap: bound the total candidates that reach evaluation across all
	// providers, keeping the highest-ranked (each provider emits its rows
	// pre-ranked, so collection order is rank order). Conservative default pending
	// soak calibration (core.AgencyMaxCandidatesPerCycle).
	if core.AgencyMaxCandidatesPerCycle > 0 && len(aggregated) > core.AgencyMaxCandidatesPerCycle {
		aggregated = aggregated[:core.AgencyMaxCandidatesPerCycle]
	}

	// Phase 2: gate + classify the capped aggregate. ProviderEvaluations is final
	// now, so index access is stable.
	for _, rc := range aggregated {
		providerEval := &summary.Record.ProviderEvaluations[rc.providerIndex]
		switch s.candidateBudgetGate(ctx, rc.candidate, providerEval, &summary) {
		case gateSkip:
			continue
		case gateError:
			return summary, errors.New("agency decision history lookup failed")
		}
		decision := s.policy.ClassifyWithBounds(rc.candidate, bounds)
		outcome := outcomeForDisposition(decision.Disposition)
		auditID := ""
		if s.audit != nil {
			id, err := s.audit.RecordDecision(ctx, decision, s.cfg, outcome)
			if err != nil {
				return summary, err
			}
			auditID = id
		}
		providerEval.CandidatesIncluded++
		summary.Results = append(summary.Results, EvaluationResult{
			Decision: decision,
			AuditID:  auditID,
			Outcome:  outcome,
		})
	}
	summary.Record = evaluationRecordFromResults(summary.Record.ProviderEvaluations, summary.Results)
	if err := s.recordEvaluation(ctx, &summary); err != nil {
		return summary, err
	}
	return summary, nil
}

func outcomeForDisposition(disposition string) string {
	switch disposition {
	case DispositionExecuteAllowed:
		return "ready_to_execute"
	case DispositionRequiresConfirmation:
		return "pending_confirmation"
	case DispositionProposeOnly:
		return "proposed"
	case DispositionObserveOnly:
		return "observed"
	case DispositionBlocked:
		return "blocked"
	default:
		return "unknown"
	}
}

type namedProvider interface {
	ProviderName() string
}

func providerName(provider CandidateProvider) string {
	if named, ok := provider.(namedProvider); ok {
		if name := named.ProviderName(); name != "" {
			return name
		}
	}
	return "unknown"
}

func evaluationRecordFromResults(providers []ProviderEvaluation, results []EvaluationResult) EvaluationRecord {
	record := EvaluationRecord{
		ProviderEvaluations: append([]ProviderEvaluation(nil), providers...),
		ProviderCount:       len(providers),
		CandidateCount:      len(results),
	}
	for _, result := range results {
		switch result.Decision.Disposition {
		case DispositionExecuteAllowed:
			record.ExecuteAllowed++
		case DispositionRequiresConfirmation:
			record.RequiresConfirmation++
		case DispositionProposeOnly:
			record.ProposeOnly++
		case DispositionObserveOnly:
			record.ObserveOnly++
		case DispositionBlocked:
			record.Blocked++
		}
	}
	if len(results) == 0 {
		record.Outcome = "no_candidates"
	} else {
		record.Outcome = "candidates_found"
	}
	return record
}

func (s *Service) recordEvaluation(ctx context.Context, summary *EvaluationSummary) error {
	if s == nil || s.audit == nil || summary == nil {
		return nil
	}
	audit, ok := s.audit.(EvaluationAuditStore)
	if !ok {
		return nil
	}
	id, err := audit.RecordEvaluation(ctx, summary.Record, s.cfg)
	if err != nil {
		return err
	}
	summary.AuditID = id
	return nil
}

type budgetGateOutcome int

const (
	gateProceed budgetGateOutcome = iota
	gateSkip
	gateError
)

// candidateBudgetGate gives evaluation memory of prior decisions. Order:
// parked-window skip (silent), cooldown skip (silent, stops per-cycle audit
// bloat), attempt-budget parking (records ONE parked decision and emits one
// parked result for operator notification). History errors fail the
// evaluation loudly rather than silently re-opening the runaway-loop class.
func (s *Service) candidateBudgetGate(ctx context.Context, candidate CandidateAction, providerEval *ProviderEvaluation, summary *EvaluationSummary) budgetGateOutcome {
	history, ok := s.audit.(DecisionHistoryStore)
	if !ok {
		return gateProceed
	}
	now := s.now()

	if s.cfg.ParkRetryAfterHours > 0 {
		parkedAt, parked, err := history.LastParkedAt(ctx, candidate.ID)
		if err != nil {
			return gateError
		}
		if parked {
			if at, ok := parseStoredTime(parkedAt); ok &&
				now.Before(at.Add(time.Duration(s.cfg.ParkRetryAfterHours)*time.Hour)) {
				providerEval.SkippedParked++
				return gateSkip
			}
		}
	}

	if s.cfg.DecisionCooldownMinutes > 0 {
		since := formatStoredTime(now.Add(-time.Duration(s.cfg.DecisionCooldownMinutes) * time.Minute))
		count, err := history.DecisionCount(ctx, candidate.ID, since)
		if err != nil {
			return gateError
		}
		if count > 0 {
			providerEval.SkippedCooldown++
			return gateSkip
		}
	}

	if s.cfg.MaxCandidateAttempts > 0 {
		attemptCap := s.cfg.MaxCandidateAttempts
		if IsReadOnlyActionClass(candidate.ActionClass) && s.cfg.MaxDiagnoseAttempts > 0 && s.cfg.MaxDiagnoseAttempts < attemptCap {
			attemptCap = s.cfg.MaxDiagnoseAttempts
		}
		windowHours := s.cfg.AttemptWindowHours
		if windowHours <= 0 {
			windowHours = 24
		}
		since := formatStoredTime(now.Add(-time.Duration(windowHours) * time.Hour))
		attempts, err := history.ExecutedAttemptCount(ctx, candidate.ID, since)
		if err != nil {
			return gateError
		}
		if attempts >= attemptCap {
			decision := Decision{
				CandidateID: strings.TrimSpace(candidate.ID),
				Summary:     strings.TrimSpace(candidate.Summary),
				Scope:       strings.TrimSpace(candidate.Scope),
				ActionClass: strings.TrimSpace(candidate.ActionClass),
				Disposition: DispositionObserveOnly,
				Reason: fmt.Sprintf(
					"parked after %d executed attempts within %dh without resolution; will not retry before %dh pass; address or dismiss the underlying item to revive it",
					attempts, windowHours, s.cfg.ParkRetryAfterHours),
				EvidenceRefs: append([]string(nil), candidate.EvidenceRefs...),
			}
			auditID := ""
			if s.audit != nil {
				id, err := s.audit.RecordDecision(ctx, decision, s.cfg, OutcomeParked)
				if err != nil {
					return gateError
				}
				auditID = id
			}
			providerEval.Parked++
			summary.Results = append(summary.Results, EvaluationResult{
				Decision: decision,
				AuditID:  auditID,
				Outcome:  OutcomeParked,
			})
			return gateSkip
		}
	}
	return gateProceed
}
