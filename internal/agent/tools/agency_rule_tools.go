package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// DecideRuleProposalTool lets the operator confirm or decline a pending standing agency-rule
// proposal in plain English without specifying an ID or slash command.
type DecideRuleProposalTool struct {
	store *db.Store
}

// NewDecideRuleProposalTool constructs the operator-only standing-rule proposal decision tool.
func NewDecideRuleProposalTool(store *db.Store) *DecideRuleProposalTool {
	return &DecideRuleProposalTool{store: store}
}

func (t *DecideRuleProposalTool) Name() string { return "decide_rule_proposal" }

func (t *DecideRuleProposalTool) Risk() RiskLevel { return RiskSafe }

func (t *DecideRuleProposalTool) Description() string {
	return "Confirm or decline a pending standing agency-rule proposal when the operator replies in plain English (for example 'yes save that rule', 'go ahead', 'no skip it'). Neither id nor reason is required: omit id to decide the newest pending rule proposal, or pass topic_hint to match by quote or topic."
}

func (t *DecideRuleProposalTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"decision": {
				"type": "string",
				"enum": ["confirmed", "declined"],
				"description": "Whether the operator confirmed or declined the standing rule proposal."
			},
			"id": {
				"type": "string",
				"description": "Optional full or short rule proposal ID. Omit when the operator did not give an ID."
			},
			"topic_hint": {
				"type": "string",
				"description": "Optional keyword or phrase from the quote or topic when multiple rule proposals are pending."
			},
			"reason": {
				"type": "string",
				"description": "Optional reason from the operator; leave empty if none was given."
			}
		},
		"required": ["decision"]
	}`)
}

func (t *DecideRuleProposalTool) Execute(ctx context.Context, args string, tctx *Context) (*Result, error) {
	if tctx == nil || tctx.Authority < core.AuthorityOperator {
		return nil, fmt.Errorf("forbidden: only the operator can confirm or decline standing rule proposals")
	}
	if t.store == nil {
		return nil, core.NewError(core.ErrDatabase, "store is not available")
	}
	var in struct {
		Decision  string `json:"decision"`
		ID        string `json:"id"`
		TopicHint string `json:"topic_hint"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	confirm, err := parseRuleDecision(in.Decision)
	if err != nil {
		return nil, err
	}

	repo := db.NewAgencyRuleProposalsRepository(t.store)
	chosen, found, err := resolvePendingRuleProposal(ctx, repo, in.ID, in.TopicHint)
	if err != nil {
		return nil, err
	}
	if !found {
		return &Result{Output: "There are no pending standing rule proposals to decide."}, nil
	}
	if chosen.Status != db.RuleProposalPending {
		return nil, fmt.Errorf("rule proposal is already %s", chosen.Status)
	}

	scenarioTitle := strings.ReplaceAll(chosen.ActionClass, "_", " ")
	postureLabel := agency.HumanizePosture(chosen.Posture)
	if sc, ok := agency.ScenarioByID(chosen.ScenarioID); ok {
		scenarioTitle = sc.Title
		postureLabel = agency.OptionLabel(sc, chosen.Posture)
	}
	reason := strings.TrimSpace(in.Reason)
	if !confirm {
		if err := repo.DecideProposal(ctx, chosen.ID, db.RuleProposalDeclined, reason); err != nil {
			return nil, err
		}
		return &Result{Output: fmt.Sprintf("Declined standing rule proposal for %s. Your current settings were not changed.", scenarioTitle)}, nil
	}
	bounds, err := agency.BoundsFromAnswers(map[string]string{chosen.ScenarioID: chosen.Posture}, agency.BoundSourceConversation)
	if err != nil {
		return nil, fmt.Errorf("rule proposal violates agency policy: %w", err)
	}
	if err := db.NewAgencyBoundsRepository(t.store).UpsertBounds(ctx, bounds); err != nil {
		return nil, err
	}
	if err := repo.DecideProposal(ctx, chosen.ID, db.RuleProposalConfirmed, reason); err != nil {
		return nil, err
	}
	return &Result{Output: fmt.Sprintf("Saved standing rule for %s: %s.", scenarioTitle, postureLabel)}, nil
}

func parseRuleDecision(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "confirmed", "confirm", "accepted", "accept", "yes":
		return true, nil
	case "declined", "decline", "rejected", "reject", "no":
		return false, nil
	default:
		return false, fmt.Errorf("decision must be 'confirmed' or 'declined', got %q", raw)
	}
}

func resolvePendingRuleProposal(ctx context.Context, repo *db.AgencyRuleProposalsRepository, id, topicHint string) (db.AgencyRuleProposal, bool, error) {
	if targetID := strings.TrimSpace(id); targetID != "" {
		fullID, err := repo.ResolveProposalID(ctx, targetID)
		if err != nil {
			return db.AgencyRuleProposal{}, false, fmt.Errorf("rule proposal %q: %w", targetID, err)
		}
		prop, err := repo.ProposalByID(ctx, fullID)
		if err != nil {
			return db.AgencyRuleProposal{}, false, err
		}
		return prop, true, nil
	}
	pending, err := repo.PendingProposals(ctx, 20)
	if err != nil {
		return db.AgencyRuleProposal{}, false, err
	}
	if len(pending) == 0 {
		return db.AgencyRuleProposal{}, false, nil
	}
	if hint := strings.ToLower(strings.TrimSpace(topicHint)); hint != "" {
		for _, p := range pending {
			haystack := p.Quote + " " + p.Rationale + " " + p.ScenarioID + " " + p.ActionClass
			if sc, ok := agency.ScenarioByID(p.ScenarioID); ok {
				haystack += " " + sc.Title
			}
			if strings.Contains(strings.ToLower(haystack), hint) {
				return p, true, nil
			}
		}
	}
	return pending[0], true, nil
}

// DecideGrantRequestTool lets the operator grant or deny a pending earned-autonomy request
// in plain English without specifying an ID or slash command.
type DecideGrantRequestTool struct {
	store *db.Store
}

// NewDecideGrantRequestTool constructs the operator-only grant request decision tool.
func NewDecideGrantRequestTool(store *db.Store) *DecideGrantRequestTool {
	return &DecideGrantRequestTool{store: store}
}

func (t *DecideGrantRequestTool) Name() string { return "decide_grant_request" }

func (t *DecideGrantRequestTool) Risk() RiskLevel { return RiskSafe }

func (t *DecideGrantRequestTool) Description() string {
	return "Grant or deny a pending earned-autonomy request when the operator replies in plain English (for example 'yes go ahead and handle those', 'no keep asking'). Neither id nor reason is required: omit id to decide the newest pending request, or pass topic_hint to match by task category."
}

func (t *DecideGrantRequestTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"decision": {
				"type": "string",
				"enum": ["granted", "denied"],
				"description": "Whether the operator granted or denied autonomous handling for this task category."
			},
			"id": {
				"type": "string",
				"description": "Optional full or short grant request ID. Omit when the operator did not give an ID."
			},
			"topic_hint": {
				"type": "string",
				"description": "Optional keyword or phrase matching the task category when multiple requests are pending."
			},
			"reason": {
				"type": "string",
				"description": "Optional reason from the operator; leave empty if none was given."
			}
		},
		"required": ["decision"]
	}`)
}

func (t *DecideGrantRequestTool) Execute(ctx context.Context, args string, tctx *Context) (*Result, error) {
	if tctx == nil || tctx.Authority < core.AuthorityOperator {
		return nil, fmt.Errorf("forbidden: only the operator can grant or deny autonomy requests")
	}
	if t.store == nil {
		return nil, core.NewError(core.ErrDatabase, "store is not available")
	}
	var in struct {
		Decision  string `json:"decision"`
		ID        string `json:"id"`
		TopicHint string `json:"topic_hint"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	grant, err := parseGrantDecision(in.Decision)
	if err != nil {
		return nil, err
	}

	repo := db.NewAgencyRepository(t.store)
	chosen, found, err := resolvePendingGrantRequest(ctx, repo, in.ID, in.TopicHint)
	if err != nil {
		return nil, err
	}
	if !found {
		return &Result{Output: "There are no pending autonomy requests to decide."}, nil
	}
	g, err := db.AnswerGrantRequest(ctx, t.store, chosen.ID, grant, strings.TrimSpace(in.Reason),
		agency.GrantedScenarioID(chosen.ActionClass), agency.BoundPostureGranted, agency.BoundSourceEarned)
	if err != nil {
		return nil, err
	}
	label := strings.ReplaceAll(g.ActionClass, "_", " ")
	if sc, ok := agency.ScenarioByActionClass(g.ActionClass); ok {
		label = strings.ToLower(sc.Title)
	}
	if grant {
		return &Result{Output: fmt.Sprintf("Granted: I may now handle %s tasks on my own. Sensitive actions will still ask first.", label)}, nil
	}
	return &Result{Output: fmt.Sprintf("Denied: I will keep asking before %s tasks.", label)}, nil
}

func parseGrantDecision(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "granted", "grant", "accepted", "accept", "yes":
		return true, nil
	case "denied", "deny", "declined", "decline", "rejected", "reject", "no":
		return false, nil
	default:
		return false, fmt.Errorf("decision must be 'granted' or 'denied', got %q", raw)
	}
}

func resolvePendingGrantRequest(ctx context.Context, repo *db.AgencyRepository, id, topicHint string) (db.AgencyGrantRequest, bool, error) {
	if targetID := strings.TrimSpace(id); targetID != "" {
		fullID, err := repo.ResolveGrantRequestID(ctx, targetID)
		if err != nil {
			return db.AgencyGrantRequest{}, false, fmt.Errorf("grant request %q: %w", targetID, err)
		}
		g, err := repo.GrantRequest(ctx, fullID)
		if err != nil {
			return db.AgencyGrantRequest{}, false, err
		}
		return g, true, nil
	}
	pending, err := repo.PendingGrantRequests(ctx)
	if err != nil {
		return db.AgencyGrantRequest{}, false, err
	}
	if len(pending) == 0 {
		return db.AgencyGrantRequest{}, false, nil
	}
	if hint := strings.ToLower(strings.TrimSpace(topicHint)); hint != "" {
		for _, g := range pending {
			haystack := g.ActionClass
			if sc, ok := agency.ScenarioByActionClass(g.ActionClass); ok {
				haystack += " " + sc.Title
			}
			if strings.Contains(strings.ToLower(haystack), hint) {
				return g, true, nil
			}
		}
	}
	return pending[0], true, nil
}
