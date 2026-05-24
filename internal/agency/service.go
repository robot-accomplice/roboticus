package agency

import (
	"context"
	"errors"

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

type EvaluationResult struct {
	Decision Decision `json:"decision"`
	AuditID  string   `json:"audit_id"`
	Outcome  string   `json:"outcome"`
}

type ProviderEvaluation struct {
	Provider             string `json:"provider"`
	CandidatesDiscovered int    `json:"candidates_discovered"`
	CandidatesIncluded   int    `json:"candidates_included"`
	SkippedByAgencyLevel int    `json:"skipped_by_agency_level"`
}

type EvaluationRecord struct {
	ProviderEvaluations  []ProviderEvaluation `json:"provider_evaluations"`
	CandidateCount       int                  `json:"candidate_count"`
	ProviderCount        int                  `json:"provider_count"`
	ExecuteAllowed       int                  `json:"execute_allowed"`
	RequiresConfirmation int                  `json:"requires_confirmation"`
	ProposeOnly          int                  `json:"propose_only"`
	ObserveOnly          int                  `json:"observe_only"`
	Blocked              int                  `json:"blocked"`
	Outcome              string               `json:"outcome"`
	Error                string               `json:"error,omitempty"`
}

type Service struct {
	cfg       core.AgencyConfig
	providers []CandidateProvider
	audit     AuditStore
	policy    Policy
}

func NewService(cfg core.AgencyConfig, audit AuditStore, providers ...CandidateProvider) *Service {
	return &Service{
		cfg:       cfg,
		providers: providers,
		audit:     audit,
		policy:    NewPolicy(cfg),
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
	for _, provider := range s.providers {
		if provider == nil {
			continue
		}
		providerEval := ProviderEvaluation{Provider: providerName(provider)}
		candidates, err := provider.Candidates(ctx, s.cfg)
		if err != nil {
			summary.Record.ProviderEvaluations = append(summary.Record.ProviderEvaluations, providerEval)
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
			decision := s.policy.Classify(candidate)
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
		summary.Record.ProviderEvaluations = append(summary.Record.ProviderEvaluations, providerEval)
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
