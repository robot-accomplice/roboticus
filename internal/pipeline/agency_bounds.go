package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// AgencyBoundsSnapshot is the dashboard/API read model for the Decision C questionnaire,
// saved operator bounds, pause state, pending inspiration proposals, and acceptance-rate curve.
type AgencyBoundsSnapshot struct {
	Paused    bool                           `json:"paused"`
	Scenarios []agency.QuestionnaireScenario `json:"scenarios"`
	Bounds    []core.AgencyBound             `json:"bounds"`
	Proposals []core.AgencyInspirationRow    `json:"proposals"`
	Stats     core.AgencyProposalStats       `json:"stats"`
	// Confirmations are the decisions that wait for the principal's confirm or decline.
	Confirmations []PendingConfirmation `json:"confirmations"`
	// GrantRequests are the agent's open requests to act alone in one class.
	GrantRequests []GrantRequestView `json:"grant_requests"`
	// RuleProposals are standing agency rules extracted from conversation awaiting confirmation.
	RuleProposals []RuleProposalView `json:"rule_proposals"`
}

// RuleProposalView is one conversational agency-rule proposal awaiting principal confirmation.
type RuleProposalView struct {
	ID          string `json:"id"`
	Quote       string `json:"quote"`
	ScenarioID  string `json:"scenario_id"`
	ActionClass string `json:"action_class"`
	Posture     string `json:"posture"`
	Rationale   string `json:"rationale"`
	CreatedAt   int64  `json:"created_at"`
}

// PendingConfirmation is one decision waiting for confirmation, for the dashboard.
type PendingConfirmation struct {
	ID          string `json:"id"`
	Summary     string `json:"summary"`
	ActionClass string `json:"action_class"`
	Reason      string `json:"reason"`
	CreatedAt   string `json:"created_at"`
}

// GrantRequestView is one open request to act alone, for the dashboard.
type GrantRequestView struct {
	ID          string `json:"id"`
	ActionClass string `json:"action_class"`
	Confirmed   int    `json:"confirmed"`
	Declined    int    `json:"declined"`
}

// agencySnapshotListLimit caps the pending confirmations the dashboard lists at once.
const agencySnapshotListLimit = 20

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
	agencyRepo := db.NewAgencyRepository(store)
	pending, err := agencyRepo.PendingConfirmations(ctx, agencySnapshotListLimit)
	if err != nil {
		return nil, err
	}
	confirmations := make([]PendingConfirmation, 0, len(pending))
	for _, d := range pending {
		confirmations = append(confirmations, PendingConfirmation{ID: d.ID, Summary: d.Summary, ActionClass: d.ActionClass, Reason: d.Reason, CreatedAt: d.CreatedAt})
	}
	requests, err := agencyRepo.PendingGrantRequests(ctx)
	if err != nil {
		return nil, err
	}
	grants := make([]GrantRequestView, 0, len(requests))
	for _, g := range requests {
		grants = append(grants, GrantRequestView{ID: g.ID, ActionClass: g.ActionClass, Confirmed: g.Confirmed, Declined: g.Declined})
	}
	ruleRows, err := db.NewAgencyRuleProposalsRepository(store).PendingProposals(ctx, agencySnapshotListLimit)
	if err != nil {
		return nil, err
	}
	ruleProposals := make([]RuleProposalView, 0, len(ruleRows))
	for _, rp := range ruleRows {
		ruleProposals = append(ruleProposals, RuleProposalView{
			ID:          rp.ID,
			Quote:       rp.Quote,
			ScenarioID:  rp.ScenarioID,
			ActionClass: rp.ActionClass,
			Posture:     rp.Posture,
			Rationale:   rp.Rationale,
			CreatedAt:   rp.CreatedAt,
		})
	}
	return &AgencyBoundsSnapshot{
		Paused:        cfg.Paused,
		Scenarios:     agency.DefaultQuestionnaireScenarios(),
		Bounds:        bounds,
		Proposals:     proposals,
		Stats:         stats,
		Confirmations: confirmations,
		GrantRequests: grants,
		RuleProposals: ruleProposals,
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
	inspRepo := db.NewInspirationRepository(store)
	if ideaID == "" {
		pending, perr := inspRepo.PendingInspirationIdeas(ctx, 1)
		if perr != nil {
			return perr
		}
		if len(pending) == 0 {
			return errors.New("no pending proposals to decide")
		}
		ideaID = pending[0].ID
	} else {
		fullID, err := inspRepo.ResolveIdeaID(ctx, ideaID)
		if err != nil {
			return fmt.Errorf("inspiration idea %q: %w", ideaID, err)
		}
		ideaID = fullID
	}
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

// AnswerGrantRequest records the principal's grant or denial of the agent's request to act alone
// in one action class. The id may be the short form a message shows.
func AnswerGrantRequest(ctx context.Context, store *db.Store, idOrPrefix string, grant bool, reason string) (string, error) {
	if store == nil {
		return "", core.NewError(core.ErrDatabase, "store is not available")
	}
	id, err := db.NewAgencyRepository(store).ResolveGrantRequestID(ctx, idOrPrefix)
	if err != nil {
		return "", fmt.Errorf("grant request %q: %w", idOrPrefix, err)
	}
	g, err := db.NewAgencyRepository(store).GrantRequest(ctx, id)
	if err != nil {
		return "", err
	}
	g, err = db.AnswerGrantRequest(ctx, store, id, grant, strings.TrimSpace(reason),
		agency.GrantedScenarioID(g.ActionClass), agency.BoundPostureGranted, agency.BoundSourceEarned)
	if err != nil {
		return "", err
	}
	if grant {
		return fmt.Sprintf("Granted: the agent may now do %q tasks alone. Sensitive ones still ask. Revoke it on the dashboard Agency tab.", g.ActionClass), nil
	}
	return fmt.Sprintf("Denied: %q tasks keep asking for confirmation.", g.ActionClass), nil
}

// RevokeGrant takes back a grant: the class asks for confirmation again.
func RevokeGrant(ctx context.Context, store *db.Store, actionClass, reason string) error {
	if store == nil {
		return core.NewError(core.ErrDatabase, "store is not available")
	}
	removed, err := db.RevokeGrant(ctx, store, actionClass, agency.GrantedScenarioID(actionClass), strings.TrimSpace(reason))
	if err != nil {
		return err
	}
	if !removed {
		return fmt.Errorf("no grant exists for %q", actionClass)
	}
	return nil
}

// AnswerRuleProposal records the principal's confirm or decline on a conversational agency-rule
// proposal. Confirming validates the rule against Decision C safety floors and writes it to
// agency_bounds with source "conversation"; declining leaves agency_bounds unchanged.
func AnswerRuleProposal(ctx context.Context, store *db.Store, idOrPrefix string, confirm bool, reason string) (string, error) {
	if store == nil {
		return "", core.NewError(core.ErrDatabase, "store is not available")
	}
	repo := db.NewAgencyRuleProposalsRepository(store)
	id, err := repo.ResolveProposalID(ctx, idOrPrefix)
	if err != nil {
		return "", fmt.Errorf("rule proposal %q: %w", idOrPrefix, err)
	}
	prop, err := repo.ProposalByID(ctx, id)
	if err != nil {
		return "", err
	}
	if prop.Status != db.RuleProposalPending {
		return "", fmt.Errorf("rule proposal %q is already %s", idOrPrefix, prop.Status)
	}
	if !confirm {
		if err := repo.DecideProposal(ctx, id, db.RuleProposalDeclined, strings.TrimSpace(reason)); err != nil {
			return "", err
		}
		return fmt.Sprintf("Declined rule proposal for %q. Agency bounds were not changed.", prop.ScenarioID), nil
	}
	bounds, err := agency.BoundsFromAnswers(map[string]string{prop.ScenarioID: prop.Posture}, agency.BoundSourceConversation)
	if err != nil {
		return "", fmt.Errorf("rule proposal %q violates agency policy: %w", idOrPrefix, err)
	}
	if err := db.NewAgencyBoundsRepository(store).UpsertBounds(ctx, bounds); err != nil {
		return "", err
	}
	if err := repo.DecideProposal(ctx, id, db.RuleProposalConfirmed, strings.TrimSpace(reason)); err != nil {
		return "", err
	}
	return fmt.Sprintf("Confirmed rule: %q (%s) is now set to %q.", prop.ScenarioID, prop.ActionClass, prop.Posture), nil
}
