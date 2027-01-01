package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// ManageCommitmentTool lets the agent explicitly create, list, resolve, or
// dismiss lifecycle-tracked commitments (goals, waiting-on items, deadlines)
// in the Proactive Initiative commitment ledger.
type ManageCommitmentTool struct {
	Repo *db.AgencyCommitmentRepository
}

func (t *ManageCommitmentTool) Name() string       { return "manage_commitment" }
func (t *ManageCommitmentTool) Risk() RiskLevel    { return RiskSafe }
func (t *ManageCommitmentTool) ParallelSafe() bool { return false }

func (t *ManageCommitmentTool) Description() string {
	return "Create, list, resolve, or dismiss explicit operator commitments (goals, waiting-on items, deadlines, recurring watches) so proactive agency tracks real obligations instead of raw memory snippets."
}

func (t *ManageCommitmentTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {
				"type": "string",
				"enum": ["upsert", "list", "resolve", "dismiss"],
				"description": "Operation to perform on the commitment ledger."
			},
			"id": {
				"type": "string",
				"description": "Commitment ID (optional for upsert; required for resolve/dismiss)."
			},
			"title": {
				"type": "string",
				"description": "Short plain-language description of the goal or obligation (required for upsert)."
			},
			"kind": {
				"type": "string",
				"enum": ["user_goal", "waiting_on", "deadline", "recurring_watch"],
				"description": "Category of commitment (default: user_goal)."
			},
			"status": {
				"type": "string",
				"enum": ["active", "waiting_on", "blocked", "resolved", "dismissed"],
				"description": "Lifecycle state (default: active)."
			},
			"owner": {
				"type": "string",
				"description": "Who owns the next move (operator, agent, or counterparty name/email)."
			},
			"due_at": {
				"type": "string",
				"description": "Optional UTC due timestamp (YYYY-MM-DD HH:MM:SS)."
			},
			"priority": {
				"type": "number",
				"description": "Priority from 0.1 to 1.0 (default: 0.6)."
			},
			"verification_hint": {
				"type": "string",
				"description": "How to verify whether this commitment is already resolved."
			}
		},
		"required": ["action"]
	}`)
}

func (t *ManageCommitmentTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t == nil || t.Repo == nil {
		return nil, fmt.Errorf("commitment ledger is not configured")
	}
	var in struct {
		Action           string  `json:"action"`
		ID               string  `json:"id"`
		Title            string  `json:"title"`
		Kind             string  `json:"kind"`
		Status           string  `json:"status"`
		Owner            string  `json:"owner"`
		DueAt            string  `json:"due_at"`
		Priority         float64 `json:"priority"`
		VerificationHint string  `json:"verification_hint"`
	}
	if err := json.Unmarshal([]byte(params), &in); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		rows, err := t.Repo.ActiveDue(ctx, 20)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(map[string]any{"count": len(rows), "commitments": rows})
		return &Result{Output: string(b)}, nil
	case "upsert":
		if strings.TrimSpace(in.Title) == "" {
			return nil, fmt.Errorf("title is required for upsert")
		}
		prio := in.Priority
		if prio <= 0 {
			prio = 0.6
		}
		row := core.AgencyCommitmentRow{
			ID:               strings.TrimSpace(in.ID),
			Title:            strings.TrimSpace(in.Title),
			Kind:             strings.TrimSpace(in.Kind),
			Status:           strings.TrimSpace(in.Status),
			Owner:            strings.TrimSpace(in.Owner),
			DueAt:            strings.TrimSpace(in.DueAt),
			Priority:         prio,
			VerificationHint: strings.TrimSpace(in.VerificationHint),
			SourceRef:        "tool:manage_commitment",
		}
		if err := t.Repo.Upsert(ctx, row); err != nil {
			return nil, err
		}
		return &Result{Output: fmt.Sprintf("Recorded commitment: %s (%s)", row.Title, firstNonEmptyStr(row.Kind, "user_goal"))}, nil
	case "resolve":
		if strings.TrimSpace(in.ID) == "" {
			return nil, fmt.Errorf("id is required for resolve")
		}
		if err := t.Repo.UpdateStatus(ctx, in.ID, "resolved"); err != nil {
			return nil, err
		}
		return &Result{Output: fmt.Sprintf("Marked commitment %s as resolved.", in.ID)}, nil
	case "dismiss":
		if strings.TrimSpace(in.ID) == "" {
			return nil, fmt.Errorf("id is required for dismiss")
		}
		if err := t.Repo.UpdateStatus(ctx, in.ID, "dismissed"); err != nil {
			return nil, err
		}
		return &Result{Output: fmt.Sprintf("Dismissed commitment %s.", in.ID)}, nil
	default:
		return nil, fmt.Errorf("unsupported action %q (want upsert, list, resolve, or dismiss)", in.Action)
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
