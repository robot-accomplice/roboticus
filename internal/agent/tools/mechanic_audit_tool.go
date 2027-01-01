package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

// ListMechanicAuditTool lets the agent inspect recent autonomous or confirmed
// mechanic repair actions recorded in mechanic_audit (read-only, KOP-73 / KOP-75).
type ListMechanicAuditTool struct {
	store *db.Store
}

// NewListMechanicAuditTool creates a read-only mechanic audit inspection tool.
func NewListMechanicAuditTool(store *db.Store) *ListMechanicAuditTool {
	return &ListMechanicAuditTool{store: store}
}

func (t *ListMechanicAuditTool) Name() string { return "list_mechanic_audit" }

func (t *ListMechanicAuditTool) Risk() RiskLevel { return RiskSafe }

// ParallelSafe opts this read-only tool into concurrent execution within one model response.
func (t *ListMechanicAuditTool) ParallelSafe() bool { return true }

func (t *ListMechanicAuditTool) Description() string {
	return "Inspect recent mechanic self-healing audit records (read-only), optionally filtered by domain. Reports domain, tier, outcome (applied or failed), summary, reversal instructions, and any error."
}

func (t *ListMechanicAuditTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"domain": {
				"type": "string",
				"description": "Optional mechanic domain filter (e.g. database, config, autonomic, tool-bloat)."
			},
			"limit": {
				"type": "integer",
				"description": "Maximum number of audit records to return (default 20, max 100)."
			}
		}
	}`)
}

func (t *ListMechanicAuditTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "Mechanic audit store is unavailable.", Source: "builtin"}, nil
	}
	var in struct {
		Domain string `json:"domain"`
		Limit  int    `json:"limit"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &in); err != nil {
			return nil, fmt.Errorf("invalid list_mechanic_audit arguments: %w", err)
		}
	}
	entries, err := t.store.ListMechanicAudit(ctx, strings.TrimSpace(in.Domain), in.Limit)
	if err != nil {
		return nil, fmt.Errorf("list mechanic audit: %w", err)
	}
	if len(entries) == 0 {
		return &Result{Output: "No mechanic audit records found.", Source: "builtin"}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Mechanic audit records (%d):\n", len(entries))
	for _, e := range entries {
		line := fmt.Sprintf("- [%s] %s (%s) %s: %s", e.CreatedAt, e.Domain, e.Tier, e.Outcome, e.Summary)
		if e.ErrorMsg != "" {
			line += " [error: " + e.ErrorMsg + "]"
		}
		if e.Reversal != "" {
			line += " [reversal: " + e.Reversal + "]"
		}
		b.WriteString(line + "\n")
	}
	return &Result{
		Output: strings.TrimRight(b.String(), "\n"),
		Source: "builtin",
	}, nil
}
