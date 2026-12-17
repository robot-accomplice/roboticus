package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"kopos/internal/agency"
	"kopos/internal/core"
	"kopos/internal/db"
)

// AgencyBoundsSnapshot is the dashboard/API read model for the Decision C questionnaire,
// saved operator bounds, pause state, pending inspiration proposals, and acceptance-rate curve.
type AgencyBoundsSnapshot struct {
	Paused    bool                           `json:"paused"`
	Scenarios []agency.QuestionnaireScenario `json:"scenarios"`
	Bounds    []core.AgencyBound             `json:"bounds"`
	Proposals []core.AgencyInspirationRow    `json:"proposals"`
	Stats     core.AgencyProposalStats       `json:"stats"`
}

// GetAgencyBoundsSnapshot builds the operator-facing agency questionnaire, bounds, and proposal
// triage snapshot from durable store state.
func GetAgencyBoundsSnapshot(ctx context.Context, store *db.Store, cfg core.AgencyConfig) (*AgencyBoundsSnapshot, error) {
	if store == nil {
		return nil, core.NewError(core.ErrDatabase, "store is not available")
	}
	boundsRepo := db.NewAgencyBoundsRepository(store)
	bounds, err := boundsRepo.ListBounds(ctx)
	if err != nil {
		return nil, err
	}
	stats, err := boundsRepo.ProposalStats(ctx)
	if err != nil {
		return nil, err
	}
	proposals, err := db.NewInspirationRepository(store).PendingInspirationIdeas(ctx, 20)
	if err != nil {
		return nil, err
	}
	return &AgencyBoundsSnapshot{
		Paused:    cfg.Paused,
		Scenarios: agency.DefaultQuestionnaireScenarios(),
		Bounds:    bounds,
		Proposals: proposals,
		Stats:     stats,
	}, nil
}

// SaveAgencyQuestionnaireAnswers validates scenario answers against Decision C safety floors and
// persists them into agency_bounds.
func SaveAgencyQuestionnaireAnswers(ctx context.Context, store *db.Store, answers map[string]string, source string) ([]core.AgencyBound, error) {
	if store == nil {
		return nil, core.NewError(core.ErrDatabase, "store is not available")
	}
	bounds, err := agency.BoundsFromAnswers(answers, source)
	if err != nil {
		return nil, err
	}
	if err := db.NewAgencyBoundsRepository(store).UpsertBounds(ctx, bounds); err != nil {
		return nil, err
	}
	return db.NewAgencyBoundsRepository(store).ListBounds(ctx)
}

// DecideInspirationIdea records the principal's accept or reject decision on a pending Phase 3
// reflection proposal, updating inspiration_ideas and recording an audit row in agency_decisions.
func DecideInspirationIdea(ctx context.Context, store *db.Store, cfg core.AgencyConfig, ideaID, decision, reason string) error {
	if store == nil {
		return core.NewError(core.ErrDatabase, "store is not available")
	}
	ideaID = strings.TrimSpace(ideaID)
	decision = strings.ToLower(strings.TrimSpace(decision))
	if decision != "accepted" && decision != "rejected" {
		return fmt.Errorf("agency idea decision must be 'accepted' or 'rejected', got %q", decision)
	}
	fullID, err := db.NewInspirationRepository(store).ResolveIdeaID(ctx, ideaID)
	if err != nil {
		return fmt.Errorf("inspiration idea %q: %w", ideaID, err)
	}
	ideaID = fullID
	boundsRepo := db.NewAgencyBoundsRepository(store)
	idea, err := boundsRepo.GetIdea(ctx, ideaID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("inspiration idea %q not found", ideaID)
	}
	if err != nil {
		return err
	}
	if idea.Status != "pending" {
		return fmt.Errorf("inspiration idea %q is already %s", ideaID, idea.Status)
	}
	principalReason := strings.TrimSpace(reason)
	if err := db.NewInspirationRepository(store).DecideIdea(ctx, ideaID, decision, principalReason); err != nil {
		if errors.Is(err, db.ErrIdeaNotPending) {
			return fmt.Errorf("inspiration idea %q was decided by another request", ideaID)
		}
		return err
	}
	auditReason := principalReason
	if auditReason == "" {
		auditReason = "operator " + decision + " proposal in dashboard"
	}
	if _, err := db.NewAgencyRepository(store).RecordDecision(ctx, core.AgencyDecision{
		CandidateID:  agency.InspirationCandidatePrefix + idea.ID,
		Summary:      fmt.Sprintf("Idea: %s (%s)", idea.Title, idea.NextStep),
		Scope:        "memory",
		ActionClass:  agency.ActionClassProposeIdea,
		Disposition:  agency.DispositionProposeOnly,
		Reason:       auditReason,
		EvidenceRefs: idea.EvidenceRefs,
	}, cfg, decision); err != nil {
		return fmt.Errorf("record decision audit for idea %q: %w", ideaID, err)
	}
	return nil
}
