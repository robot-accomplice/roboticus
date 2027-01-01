package agency

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

const (
	// CommitmentCandidatePrefix prefixes candidate IDs emitted from the live
	// commitments ledger.
	CommitmentCandidatePrefix = "commitment-"
	defaultCommitmentLimit    = 10
)

type commitmentSource interface {
	ActiveDue(ctx context.Context, limit int) ([]core.AgencyCommitmentRow, error)
}

// CommitmentProvider turns active, lifecycle-tracked commitments (goals,
// waiting-on items, deadlines, blockers) into grounded agency candidates.
type CommitmentProvider struct {
	q     commitmentSource
	limit int
}

// NewCommitmentProvider creates a CommitmentProvider backed by q.
func NewCommitmentProvider(q commitmentSource) *CommitmentProvider {
	return &CommitmentProvider{q: q, limit: defaultCommitmentLimit}
}

func (p *CommitmentProvider) ProviderName() string {
	return "commitments"
}

func (p *CommitmentProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	if p == nil || p.q == nil || (!contains(cfg.AllowedScopes, "tasks") && !contains(cfg.AllowedScopes, "memory")) {
		return nil, nil
	}
	rows, err := p.q.ActiveDue(ctx, p.limit)
	if err != nil {
		return nil, err
	}
	out := make([]CandidateAction, 0, len(rows))
	for _, c := range rows {
		if c.Status == "resolved" || c.Status == "dismissed" || strings.TrimSpace(c.Title) == "" {
			continue
		}
		if isSelfReferentialAgencyNoise(c.Title) {
			continue
		}
		actionClass := ActionClassObserve
		switch c.Status {
		case "blocked", "waiting_on":
			actionClass = ActionClassPrepareBrief
		default:
			if c.DueAt != "" {
				actionClass = ActionClassPrepareBrief
			}
		}
		refs := []string{"commitment:" + c.ID}
		if strings.TrimSpace(c.SourceRef) != "" {
			refs = append(refs, strings.TrimSpace(c.SourceRef))
		}
		summary := fmt.Sprintf("Commitment (%s/%s): %s", c.Kind, c.Status, strings.TrimSpace(c.Title))
		if c.DueAt != "" {
			summary += fmt.Sprintf(" [due %s]", c.DueAt)
		}
		if c.VerificationHint != "" {
			summary += fmt.Sprintf(" (check: %s)", strings.TrimSpace(c.VerificationHint))
		}
		out = append(out, CandidateAction{
			ID:                 CommitmentCandidatePrefix + c.ID,
			Summary:            summary,
			Scope:              "tasks",
			ActionClass:        actionClass,
			MinimumAgencyLevel: core.AgencyLevelConservative,
			Risk:               "low",
			EvidenceRefs:       refs,
		})
	}
	return out, nil
}
