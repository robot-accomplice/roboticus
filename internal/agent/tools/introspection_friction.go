package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

// GetFrictionReportTool aggregates operational friction metrics from turn_diagnostics
// and tool_calls over a lookback window so the agent can run deterministic self-audits
// without manually reading dozens of raw turns (#459).
type GetFrictionReportTool struct {
	store *db.Store
}

// NewGetFrictionReportTool creates a read-only systemic friction report tool.
func NewGetFrictionReportTool(store *db.Store) *GetFrictionReportTool {
	return &GetFrictionReportTool{store: store}
}

func (t *GetFrictionReportTool) Name() string { return "get_friction_report" }

func (t *GetFrictionReportTool) Risk() RiskLevel { return RiskSafe }

// ParallelSafe opts this read-only tool into concurrent execution within one model response.
func (t *GetFrictionReportTool) ParallelSafe() bool { return true }

func (t *GetFrictionReportTool) Description() string {
	return "Generate a deterministic operational friction report over recent turns (read-only). " +
		"Aggregates turn latency percentiles (P50/P95/max), error rates, guard retries, fallbacks, " +
		"context token saturation, tool chatter ratio, recurring diagnosis clusters (with sample turn_ids), " +
		"and top failed or denied tools."
}

func (t *GetFrictionReportTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"hours": {
				"type": "integer",
				"description": "Lookback window in hours (default 24, max 168)."
			}
		}
	}`)
}

func (t *GetFrictionReportTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "Diagnostics store is unavailable.", Source: "builtin"}, nil
	}
	var in struct {
		Hours int `json:"hours"`
	}
	if strings.TrimSpace(params) != "" {
		if err := json.Unmarshal([]byte(params), &in); err != nil {
			return nil, fmt.Errorf("invalid get_friction_report arguments: %w", err)
		}
	}
	report, err := db.NewRouteQueries(t.store).BuildFrictionReport(ctx, in.Hours)
	if err != nil {
		return nil, fmt.Errorf("build friction report: %w", err)
	}
	return &Result{
		Output: formatFrictionReport(report),
		Source: "builtin",
	}, nil
}

func formatFrictionReport(r *db.FrictionReport) string {
	if r == nil || r.TotalTurns == 0 {
		hours := 24
		if r != nil && r.WindowHours > 0 {
			hours = r.WindowHours
		}
		return fmt.Sprintf("Systemic Friction Report (last %dh): no recorded turns.", hours)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Systemic Friction Report (last %dh):\n", r.WindowHours)
	fmt.Fprintf(&b, "- Turns: %d total, %d non-ok\n", r.TotalTurns, r.NonOKTurns)
	fmt.Fprintf(&b, "- Latency (total_ms): P50=%dms P95=%dms max=%dms\n", r.TotalMsP50, r.TotalMsP95, r.TotalMsMax)
	if r.InferenceMsP50 > 0 || r.FrameworkStageMsP50 > 0 {
		fmt.Fprintf(&b, "- Breakdown: inference P50=%dms P95=%dms | framework P50=%dms P95=%dms\n",
			r.InferenceMsP50, r.InferenceMsP95, r.FrameworkStageMsP50, r.FrameworkStageMsP95)
	}
	fmt.Fprintf(&b, "- Friction counters: guard_retries=%d (%d turns), fallbacks=%d (%d turns), replay_suppressions=%d, context_pressure=%d turns, resource_pressure=%d turns\n",
		r.GuardRetryTotal, r.GuardRetryTurns, r.FallbackTotal, r.FallbackTurns,
		r.ReplaySuppressionTotal, r.ContextPressureTurns, r.ResourcePressureTurns)
	fmt.Fprintf(&b, "- Context saturation: assembled_tokens avg=%d max=%d | tool_schema_tokens avg=%d max=%d\n",
		r.AvgAssembledTokens, r.MaxAssembledTokens, r.AvgToolSchemaTokens, r.MaxToolSchemaTokens)
	fmt.Fprintf(&b, "- Tool chatter (ok turns): avg=%.2f tools/turn, max=%d\n",
		r.AvgToolsPerOKTurn, r.MaxToolsPerOKTurn)

	if len(r.DiagnosisClusters) > 0 {
		b.WriteString("- Top diagnosis clusters:\n")
		for _, c := range r.DiagnosisClusters {
			fmt.Fprintf(&b, "  - %s: %d (samples: %s)\n", c.Diagnosis, c.Count, strings.Join(c.SampleTurnIDs, ", "))
		}
	}
	if len(r.ToolIssues) > 0 {
		b.WriteString("- Top failed/denied tools:\n")
		for _, ti := range r.ToolIssues {
			fmt.Fprintf(&b, "  - %s [%s]: %d\n", ti.ToolName, ti.Status, ti.Count)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
