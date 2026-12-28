package db

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

const (
	defaultFrictionReportHours = 24
	maxFrictionReportHours     = 168
	maxDiagnosisClusters       = 8
	maxDiagnosisSampleTurnIDs  = 3
	maxToolIssueRows           = 10
)

// FrictionDiagnosisCluster groups recurring primary_diagnosis values with sample turn IDs
// so an agent can drill into specific turns with get_turn_diagnostics (#459).
type FrictionDiagnosisCluster struct {
	Diagnosis     string
	Count         int
	SampleTurnIDs []string
}

// FrictionToolIssue groups failed or denied tool executions from tool_calls (#459).
type FrictionToolIssue struct {
	ToolName string
	Status   string
	Count    int
}

// FrictionReport aggregates operational friction metrics over a lookback window
// from turn_diagnostics and tool_calls. Computed deterministically in Go so local
// models do not manually aggregate dozens of raw turn records (#459).
type FrictionReport struct {
	WindowHours int
	TotalTurns  int
	NonOKTurns  int

	TotalMsP50          int64
	TotalMsP95          int64
	TotalMsMax          int64
	InferenceMsP50      int64
	InferenceMsP95      int64
	FrameworkStageMsP50 int64
	FrameworkStageMsP95 int64

	GuardRetryTurns        int
	GuardRetryTotal        int64
	FallbackTurns          int
	FallbackTotal          int64
	ReplaySuppressionTotal int64
	ContextPressureTurns   int
	ResourcePressureTurns  int

	// Context saturation (Duncan review #1).
	AvgAssembledTokens  int64
	MaxAssembledTokens  int64
	AvgToolSchemaTokens int64
	MaxToolSchemaTokens int64

	// Tool chatter ratio on completed turns (Duncan review #4).
	AvgToolsPerOKTurn float64
	MaxToolsPerOKTurn int64

	DiagnosisClusters []FrictionDiagnosisCluster
	ToolIssues        []FrictionToolIssue
}

// BuildFrictionReport aggregates turn_diagnostics and tool_calls over the last N hours
// (default 24, clamped to [1, 168]).
func (rq *RouteQueries) BuildFrictionReport(ctx context.Context, hours int) (*FrictionReport, error) {
	if hours <= 0 {
		hours = defaultFrictionReportHours
	}
	if hours > maxFrictionReportHours {
		hours = maxFrictionReportHours
	}
	windowArg := fmt.Sprintf("-%d hours", hours)
	report := &FrictionReport{WindowHours: hours}

	rows, err := rq.q.QueryContext(ctx,
		`SELECT turn_id, status, total_ms, total_inference_ms, framework_stage_ms,
		        tool_call_count, guard_retry_count, fallback_count, replay_suppression_count,
		        COALESCE(context_pressure, ''), COALESCE(resource_pressure, ''),
		        request_assembled_tokens, request_tool_schema_tokens,
		        COALESCE(primary_diagnosis, '')
		   FROM turn_diagnostics
		  WHERE created_at >= datetime('now', ?)
		  ORDER BY created_at DESC`, windowArg)
	if err != nil {
		return nil, fmt.Errorf("query turn_diagnostics for friction report: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var (
		totalLatencies     []int64
		inferenceLatencies []int64
		frameworkLatencies []int64
		assembledSum       int64
		schemaSum          int64
		okTurns            int
		okToolCallsSum     int64
		clusters           = map[string]*FrictionDiagnosisCluster{}
	)

	for rows.Next() {
		var (
			turnID, status, ctxPressure, resPressure, diag string
			totalMs, infMs, fwMs                           int64
			toolCalls, guardRetries, fallbacks, replays    int64
			assembledTokens, schemaTokens                  int64
		)
		if err := rows.Scan(
			&turnID, &status, &totalMs, &infMs, &fwMs,
			&toolCalls, &guardRetries, &fallbacks, &replays,
			&ctxPressure, &resPressure,
			&assembledTokens, &schemaTokens,
			&diag,
		); err != nil {
			return nil, fmt.Errorf("scan turn_diagnostics row: %w", err)
		}
		report.TotalTurns++
		if strings.ToLower(strings.TrimSpace(status)) != "ok" {
			report.NonOKTurns++
		} else {
			okTurns++
			okToolCallsSum += toolCalls
			if toolCalls > report.MaxToolsPerOKTurn {
				report.MaxToolsPerOKTurn = toolCalls
			}
		}

		totalLatencies = append(totalLatencies, totalMs)
		if totalMs > report.TotalMsMax {
			report.TotalMsMax = totalMs
		}
		if infMs > 0 {
			inferenceLatencies = append(inferenceLatencies, infMs)
		}
		if fwMs > 0 {
			frameworkLatencies = append(frameworkLatencies, fwMs)
		}

		if guardRetries > 0 {
			report.GuardRetryTurns++
			report.GuardRetryTotal += guardRetries
		}
		if fallbacks > 0 {
			report.FallbackTurns++
			report.FallbackTotal += fallbacks
		}
		report.ReplaySuppressionTotal += replays

		if isElevatedPressure(ctxPressure) {
			report.ContextPressureTurns++
		}
		if isElevatedPressure(resPressure) {
			report.ResourcePressureTurns++
		}

		assembledSum += assembledTokens
		if assembledTokens > report.MaxAssembledTokens {
			report.MaxAssembledTokens = assembledTokens
		}
		schemaSum += schemaTokens
		if schemaTokens > report.MaxToolSchemaTokens {
			report.MaxToolSchemaTokens = schemaTokens
		}

		if d := strings.TrimSpace(diag); d != "" {
			c, ok := clusters[d]
			if !ok {
				c = &FrictionDiagnosisCluster{Diagnosis: d}
				clusters[d] = c
			}
			c.Count++
			if len(c.SampleTurnIDs) < maxDiagnosisSampleTurnIDs && turnID != "" {
				c.SampleTurnIDs = append(c.SampleTurnIDs, turnID)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if report.TotalTurns > 0 {
		report.TotalMsP50 = percentileInt64(totalLatencies, 50)
		report.TotalMsP95 = percentileInt64(totalLatencies, 95)
		report.InferenceMsP50 = percentileInt64(inferenceLatencies, 50)
		report.InferenceMsP95 = percentileInt64(inferenceLatencies, 95)
		report.FrameworkStageMsP50 = percentileInt64(frameworkLatencies, 50)
		report.FrameworkStageMsP95 = percentileInt64(frameworkLatencies, 95)
		report.AvgAssembledTokens = assembledSum / int64(report.TotalTurns)
		report.AvgToolSchemaTokens = schemaSum / int64(report.TotalTurns)
	}
	if okTurns > 0 {
		report.AvgToolsPerOKTurn = float64(okToolCallsSum) / float64(okTurns)
	}

	clusterList := make([]FrictionDiagnosisCluster, 0, len(clusters))
	for _, c := range clusters {
		clusterList = append(clusterList, *c)
	}
	sort.Slice(clusterList, func(i, j int) bool {
		if clusterList[i].Count != clusterList[j].Count {
			return clusterList[i].Count > clusterList[j].Count
		}
		return clusterList[i].Diagnosis < clusterList[j].Diagnosis
	})
	if len(clusterList) > maxDiagnosisClusters {
		clusterList = clusterList[:maxDiagnosisClusters]
	}
	report.DiagnosisClusters = clusterList

	toolRows, err := rq.q.QueryContext(ctx,
		`SELECT tool_name, status, COUNT(*) AS cnt
		   FROM tool_calls
		  WHERE created_at >= datetime('now', ?)
		    AND LOWER(COALESCE(status, '')) NOT IN ('ok', 'success', 'succeeded', '')
		  GROUP BY tool_name, status
		  ORDER BY cnt DESC, tool_name ASC, status ASC
		  LIMIT ?`, windowArg, maxToolIssueRows)
	if err != nil {
		return nil, fmt.Errorf("query tool_calls for friction report: %w", err)
	}
	defer func() { _ = toolRows.Close() }()

	for toolRows.Next() {
		var issue FrictionToolIssue
		if err := toolRows.Scan(&issue.ToolName, &issue.Status, &issue.Count); err != nil {
			return nil, fmt.Errorf("scan tool_calls issue row: %w", err)
		}
		report.ToolIssues = append(report.ToolIssues, issue)
	}
	if err := toolRows.Err(); err != nil {
		return nil, err
	}

	return report, nil
}

func isElevatedPressure(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "none", "low", "normal", "ok":
		return false
	default:
		return true
	}
}

func percentileInt64(vals []int64, pct int) int64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]int64, len(vals))
	copy(cp, vals)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := (pct*(len(cp)-1) + 50) / 100
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}
