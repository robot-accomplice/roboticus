package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/db"
)

// ListSessionsTool lets the agent inspect recent sessions in its own store
// without needing raw SQL or CLI access (KOP-73).
type ListSessionsTool struct {
	store *db.Store
}

// NewListSessionsTool creates a read-only session listing tool backed by store.
func NewListSessionsTool(store *db.Store) *ListSessionsTool {
	return &ListSessionsTool{store: store}
}

func (t *ListSessionsTool) Name() string { return "list_sessions" }

func (t *ListSessionsTool) Risk() RiskLevel { return RiskSafe }

func (t *ListSessionsTool) Description() string {
	return "List recent conversation sessions for this agent (read-only). Returns session IDs, nicknames, status, model, and last activity timestamps."
}

func (t *ListSessionsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"limit": {
				"type": "integer",
				"description": "Maximum number of sessions to return (default 10, max 50)."
			}
		}
	}`)
}

func (t *ListSessionsTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "Session store is unavailable.", Source: "builtin"}, nil
	}
	var in struct {
		Limit int `json:"limit"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &in); err != nil {
			return nil, fmt.Errorf("invalid parameters: %w", err)
		}
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	agentID := "default"
	if tctx != nil && strings.TrimSpace(tctx.AgentID) != "" {
		agentID = tctx.AgentID
	}
	sessions, err := t.store.ListSessions(ctx, agentID, limit)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	if len(sessions) == 0 {
		return &Result{Output: fmt.Sprintf("No sessions found for agent %q.", agentID), Source: "builtin"}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Recent sessions for agent %q (%d):\n", agentID, len(sessions))
	for _, s := range sessions {
		nick := strings.TrimSpace(s.Nickname.String)
		if !s.Nickname.Valid || nick == "" {
			nick = "(unnamed)"
		}
		model := strings.TrimSpace(s.Model.String)
		if !s.Model.Valid || model == "" {
			model = "default"
		}
		fmt.Fprintf(&b, "- %s | %s | status=%s | model=%s | updated=%s\n",
			s.ID, nick, s.Status, model, s.UpdatedAt.UTC().Format(time.RFC3339))
	}
	return &Result{
		Output: strings.TrimRight(b.String(), "\n"),
		Source: "builtin",
	}, nil
}

// GetTurnDiagnosticsTool lets the agent inspect recorded diagnostics and
// ordered events for a specific turn ID (KOP-73).
type GetTurnDiagnosticsTool struct {
	store *db.Store
}

// NewGetTurnDiagnosticsTool creates a read-only turn diagnostics inspection tool.
func NewGetTurnDiagnosticsTool(store *db.Store) *GetTurnDiagnosticsTool {
	return &GetTurnDiagnosticsTool{store: store}
}

func (t *GetTurnDiagnosticsTool) Name() string { return "get_turn_diagnostics" }

func (t *GetTurnDiagnosticsTool) Risk() RiskLevel { return RiskSafe }

func (t *GetTurnDiagnosticsTool) Description() string {
	return "Inspect recorded turn diagnostics and ordered event timeline for a turn_id (read-only). Shows model, provider, status, latency breakdown, tool calls, guard retries, and diagnostic events."
}

func (t *GetTurnDiagnosticsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"turn_id": {
				"type": "string",
				"description": "Turn identifier to inspect."
			},
			"max_events": {
				"type": "integer",
				"description": "Maximum number of diagnostic events to include (default 20, max 50)."
			}
		},
		"required": ["turn_id"]
	}`)
}

func (t *GetTurnDiagnosticsTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "Diagnostics store is unavailable.", Source: "builtin"}, nil
	}
	var in struct {
		TurnID    string `json:"turn_id"`
		MaxEvents int    `json:"max_events"`
	}
	if err := json.Unmarshal([]byte(params), &in); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}
	turnID := strings.TrimSpace(in.TurnID)
	if turnID == "" {
		return nil, fmt.Errorf("turn_id is required")
	}
	maxEvents := in.MaxEvents
	if maxEvents <= 0 {
		maxEvents = 20
	}
	if maxEvents > 50 {
		maxEvents = 50
	}

	rq := db.NewRouteQueries(t.store)
	summary, err := rq.ScanTurnDiagnostics(ctx, turnID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &Result{Output: fmt.Sprintf("No diagnostics recorded for turn %q.", turnID), Source: "builtin"}, nil
		}
		return nil, fmt.Errorf("read turn diagnostics: %w", err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Turn diagnostics for %s:\n", summary.TurnID)
	fmt.Fprintf(&b, "- session=%s channel=%s status=%s\n", summary.SessionID, summary.Channel, summary.Status)
	fmt.Fprintf(&b, "- model=%s provider=%s\n", summary.FinalModel, summary.FinalProvider)
	fmt.Fprintf(&b, "- latency: total=%dms inference=%dms tool=%dms framework=%dms\n",
		summary.TotalMs, summary.TotalInferenceMs, summary.ToolMs, summary.FrameworkStageMs)
	fmt.Fprintf(&b, "- counts: attempts=%d fallbacks=%d tools=%d guard_retries=%d\n",
		summary.InferenceAttempts, summary.FallbackCount, summary.ToolCallCount, summary.GuardRetryCount)
	if summary.PrimaryDiagnosis != "" {
		fmt.Fprintf(&b, "- diagnosis: %s (confidence=%.2f)\n", summary.PrimaryDiagnosis, summary.DiagnosisConfidence)
	}

	rows, err := rq.ListTurnDiagnosticEvents(ctx, turnID)
	if err == nil {
		defer func() { _ = rows.Close() }()
		var evLines []string
		for rows.Next() && len(evLines) < maxEvents {
			var (
				id, tid, evType, parentID, status, opSum, userSum, details, createdAt string
				seq, atMs, durMs                                                      int64
			)
			if scanErr := rows.Scan(&id, &tid, &seq, &evType, &atMs, &durMs, &parentID, &status, &opSum, &userSum, &details, &createdAt); scanErr != nil {
				break
			}
			evLines = append(evLines, fmt.Sprintf("  #%d [%s] %s (%dms): %s", seq, status, evType, durMs, opSum))
		}
		if len(evLines) > 0 {
			fmt.Fprintf(&b, "Events (%d):\n%s\n", len(evLines), strings.Join(evLines, "\n"))
		}
	}

	return &Result{
		Output: strings.TrimRight(b.String(), "\n"),
		Source: "builtin",
	}, nil
}

// ListRecentTurnsTool lets the agent list recent recorded turn IDs and
// summary metadata (optionally scoped to a session) so it can discover a
// turn_id to inspect with get_turn_diagnostics (read-only, KOP-73).
type ListRecentTurnsTool struct {
	store *db.Store
}

// NewListRecentTurnsTool creates a read-only recent-turns listing tool.
func NewListRecentTurnsTool(store *db.Store) *ListRecentTurnsTool {
	return &ListRecentTurnsTool{store: store}
}

func (t *ListRecentTurnsTool) Name() string { return "list_recent_turns" }

func (t *ListRecentTurnsTool) Risk() RiskLevel { return RiskSafe }

// ParallelSafe opts this read-only tool into concurrent execution within one model response.
func (t *ListRecentTurnsTool) ParallelSafe() bool { return true }

func (t *ListRecentTurnsTool) Description() string {
	return "List recent recorded turns from turn_diagnostics (read-only), optionally filtered by session_id. Returns turn_id, status, model, latency, tool call count, and primary diagnosis so you can follow up with get_turn_diagnostics."
}

func (t *ListRecentTurnsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"session_id": {
				"type": "string",
				"description": "Optional session ID filter."
			},
			"limit": {
				"type": "integer",
				"description": "Maximum number of recent turns to return (default 10, max 50)."
			}
		}
	}`)
}

func (t *ListRecentTurnsTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "Diagnostics store is unavailable.", Source: "builtin"}, nil
	}
	var in struct {
		SessionID string `json:"session_id"`
		Limit     int    `json:"limit"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &in); err != nil {
			return nil, fmt.Errorf("invalid parameters: %w", err)
		}
	}
	rows, err := db.NewRouteQueries(t.store).ListRecentTurnDiagnostics(ctx, strings.TrimSpace(in.SessionID), in.Limit)
	if err != nil {
		return nil, fmt.Errorf("list recent turns: %w", err)
	}
	if len(rows) == 0 {
		return &Result{Output: "No recorded turns found.", Source: "builtin"}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Recent turns (%d):\n", len(rows))
	for _, r := range rows {
		diag := ""
		if r.PrimaryDiagnosis != "" {
			diag = " diagnosis=" + r.PrimaryDiagnosis
		}
		fmt.Fprintf(&b, "- %s (session=%s channel=%s status=%s model=%s total=%dms tools=%d%s at=%s)\n",
			r.TurnID, r.SessionID, r.Channel, r.Status, r.FinalModel, r.TotalMs, r.ToolCallCount, diag, r.CreatedAt)
	}
	return &Result{
		Output: strings.TrimRight(b.String(), "\n"),
		Source: "builtin",
	}, nil
}
