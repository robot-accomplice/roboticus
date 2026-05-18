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

type EvaluationResult struct {
	Decision Decision `json:"decision"`
	AuditID  string   `json:"audit_id"`
	Outcome  string   `json:"outcome"`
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
	if s == nil {
		return nil, errors.New("agency service is nil")
	}
	var results []EvaluationResult
	for _, provider := range s.providers {
		if provider == nil {
			continue
		}
		candidates, err := provider.Candidates(ctx, s.cfg)
		if err != nil {
			return results, err
		}
		for _, candidate := range candidates {
			if !agencyLevelAllows(s.cfg.AgencyLevel, candidate.MinimumAgencyLevel) {
				continue
			}
			decision := s.policy.Classify(candidate)
			outcome := outcomeForDisposition(decision.Disposition)
			auditID := ""
			if s.audit != nil {
				id, err := s.audit.RecordDecision(ctx, decision, s.cfg, outcome)
				if err != nil {
					return results, err
				}
				auditID = id
			}
			results = append(results, EvaluationResult{
				Decision: decision,
				AuditID:  auditID,
				Outcome:  outcome,
			})
		}
	}
	return results, nil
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
