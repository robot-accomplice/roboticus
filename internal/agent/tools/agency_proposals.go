package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// DecideProposalTool lets the operator accept or reject proactive agency proposals in plain
// English without specifying an ID or a reason. When id is omitted, it matches title_hint
// against pending proposals or resolves the newest pending proposal automatically.
type DecideProposalTool struct {
	store *db.Store
}

// NewDecideProposalTool constructs the operator-only proposal decision tool.
func NewDecideProposalTool(store *db.Store) *DecideProposalTool {
	return &DecideProposalTool{store: store}
}

func (t *DecideProposalTool) Name() string { return "decide_proposal" }

func (t *DecideProposalTool) Risk() RiskLevel { return RiskSafe }

func (t *DecideProposalTool) Description() string {
	return "Accept or reject a pending proactive agency proposal when the operator responds in plain English (for example 'yes', 'go ahead', 'no thanks', 'skip that'). Neither id nor reason is required: omit id to decide the most recent pending proposal, or pass title_hint to match a specific proposal by topic."
}

func (t *DecideProposalTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"decision": {
				"type": "string",
				"enum": ["accepted", "rejected"],
				"description": "Whether the operator accepted or rejected the proposal."
			},
			"id": {
				"type": "string",
				"description": "Optional full or short proposal ID. Omit when the operator did not give an ID."
			},
			"title_hint": {
				"type": "string",
				"description": "Optional keyword or phrase from the proposal title/topic when multiple proposals are pending."
			},
			"reason": {
				"type": "string",
				"description": "Optional reason from the operator; leave empty if none was given."
			}
		},
		"required": ["decision"]
	}`)
}

func (t *DecideProposalTool) Execute(ctx context.Context, args string, tctx *Context) (*Result, error) {
	if tctx == nil || tctx.Authority < core.AuthorityOperator {
		return nil, fmt.Errorf("forbidden: only the operator can accept or reject proactive proposals")
	}
	if t.store == nil {
		return nil, core.NewError(core.ErrDatabase, "store is not available")
	}
	var in struct {
		Decision  string `json:"decision"`
		ID        string `json:"id"`
		TitleHint string `json:"title_hint"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	decision := strings.ToLower(strings.TrimSpace(in.Decision))
	if decision != "accepted" && decision != "rejected" {
		return nil, fmt.Errorf("decision must be 'accepted' or 'rejected', got %q", in.Decision)
	}

	inspRepo := db.NewInspirationRepository(t.store)
	targetID := strings.TrimSpace(in.ID)
	var chosen core.AgencyInspirationRow
	if targetID != "" {
		fullID, err := inspRepo.ResolveIdeaID(ctx, targetID)
		if err != nil {
			return nil, fmt.Errorf("proposal %q: %w", targetID, err)
		}
		idea, err := db.NewAgencyBoundsRepository(t.store).GetIdea(ctx, fullID)
		if err != nil {
			return nil, err
		}
		chosen = idea
	} else {
		pending, err := inspRepo.PendingInspirationIdeas(ctx, 20)
		if err != nil {
			return nil, err
		}
		if len(pending) == 0 {
			return &Result{Output: "There are no pending proposals to decide."}, nil
		}
		hint := strings.ToLower(strings.TrimSpace(in.TitleHint))
		matched := false
		if hint != "" {
			for _, p := range pending {
				if strings.Contains(strings.ToLower(p.Title+" "+p.NextStep), hint) {
					chosen = p
					matched = true
					break
				}
			}
		}
		if !matched {
			chosen = pending[0]
		}
	}

	reason := strings.TrimSpace(in.Reason)
	if err := inspRepo.DecideIdea(ctx, chosen.ID, decision, reason); err != nil {
		return nil, err
	}
	auditReason := fmt.Sprintf("operator %s proposal via chat", decision)
	if reason != "" {
		auditReason += ": " + reason
	}
	_, _ = db.NewAgencyRepository(t.store).RecordDecision(ctx, core.AgencyDecision{
		CandidateID:  "inspiration:" + chosen.ID,
		Summary:      chosen.Title,
		Scope:        "memory",
		ActionClass:  "propose_idea",
		Disposition:  "propose_only",
		Reason:       auditReason,
		EvidenceRefs: chosen.EvidenceRefs,
	}, core.AgencyConfig{}, decision)
	return &Result{Output: fmt.Sprintf("Recorded: %s proposal %q.", decision, chosen.Title)}, nil
}
