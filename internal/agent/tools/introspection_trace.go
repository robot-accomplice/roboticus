package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

// GetTurnTraceTool lets the agent inspect the stage-level pipeline trace for a
// recorded turn_id or trace_id (read-only, KOP-73). Pairs with list_recent_turns
// and get_turn_diagnostics so the agent can self-diagnose stage timings and errors.
type GetTurnTraceTool struct {
	store *db.Store
}

// NewGetTurnTraceTool creates a read-only pipeline-trace inspection tool.
func NewGetTurnTraceTool(store *db.Store) *GetTurnTraceTool {
	return &GetTurnTraceTool{store: store}
}

func (t *GetTurnTraceTool) Name() string { return "get_turn_trace" }

func (t *GetTurnTraceTool) Risk() RiskLevel { return RiskSafe }

// ParallelSafe opts this read-only tool into concurrent execution within one model response.
func (t *GetTurnTraceTool) ParallelSafe() bool { return true }

func (t *GetTurnTraceTool) Description() string {
	return "Inspect the stage-level pipeline trace for a turn_id or trace_id (read-only). Returns channel, total duration, and each pipeline stage's name, duration, and status."
}

func (t *GetTurnTraceTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"turn_id": {
				"type": "string",
				"description": "Turn ID or trace ID to inspect."
			}
		},
		"required": ["turn_id"]
	}`)
}

func (t *GetTurnTraceTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "Trace store is unavailable.", Source: "builtin"}, nil
	}
	var in struct {
		TurnID string `json:"turn_id"`
	}
	if err := json.Unmarshal([]byte(params), &in); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}
	id := strings.TrimSpace(in.TurnID)
	if id == "" {
		return nil, fmt.Errorf("turn_id is required")
	}

	var (
		traceID, turnID, channel, stagesJSON, createdAt string
		totalMs                                         int64
	)
	err := db.NewRouteQueries(t.store).GetTraceByIDOrTurnID(ctx, id).Scan(
		&traceID, &turnID, &channel, &totalMs, &stagesJSON, &createdAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &Result{Output: fmt.Sprintf("No pipeline trace recorded for %q.", id), Source: "builtin"}, nil
		}
		return nil, fmt.Errorf("read pipeline trace: %w", err)
	}

	var stages []struct {
		Name       string `json:"name"`
		DurationMs int64  `json:"duration_ms"`
		Status     string `json:"status"`
	}
	_ = json.Unmarshal([]byte(stagesJSON), &stages)

	var b strings.Builder
	fmt.Fprintf(&b, "Pipeline trace %s (turn=%s channel=%s total=%dms at=%s):\n", traceID, turnID, channel, totalMs, createdAt)
	if len(stages) == 0 {
		b.WriteString("- (no stage spans recorded)\n")
	} else {
		for _, s := range stages {
			status := s.Status
			if status == "" {
				status = "ok"
			}
			fmt.Fprintf(&b, "- %s: %dms [%s]\n", s.Name, s.DurationMs, status)
		}
	}
	return &Result{
		Output: strings.TrimRight(b.String(), "\n"),
		Source: "builtin",
	}, nil
}
