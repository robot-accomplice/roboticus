package tracestate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"roboticus/internal/db"
)

var ErrNotFound = errors.New("trace not found")

type SearchFilter struct {
	Limit         int
	ToolName      string
	GuardName     string
	MinDurationMS int
	Since         string
}

func ListTraces(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := db.NewRouteQueries(store).ListTracesSimple(ctx, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	traces := make([]map[string]any, 0)
	for rows.Next() {
		var id, turnID, sessionID, channel, stagesJSON, createdAt string
		var totalMs int64
		if err := rows.Scan(&id, &turnID, &sessionID, &channel, &totalMs, &stagesJSON, &createdAt); err != nil {
			return nil, err
		}
		stages := parseJSONOr(stagesJSON, []any{})
		stageCount := 0
		if parsedStages, ok := stages.([]any); ok {
			stageCount = len(parsedStages)
		}
		traces = append(traces, map[string]any{
			"id":          id,
			"turn_id":     turnID,
			"session_id":  sessionID,
			"channel":     channel,
			"total_ms":    totalMs,
			"stages":      stages,
			"stage_count": stageCount,
			"created_at":  createdAt,
			"health":      HealthFromStages(stagesJSON),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"route_family": "traces",
		"artifact":     "trace_summary_list",
		"fidelity":     "summary",
		"traces":       traces,
	}, nil
}

func ListObservabilityTraces(ctx context.Context, store *db.Store, limit int, offset int) (map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := db.NewRouteQueries(store).ListObservabilityTracesPage(ctx, limit, offset)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	traces := make([]map[string]any, 0)
	for rows.Next() {
		var id, turnID, sessionID, channel, stagesJSON, createdAt string
		var totalMs int64
		var hasDiagnostics int
		if err := rows.Scan(&id, &turnID, &sessionID, &channel, &totalMs, &stagesJSON, &createdAt, &hasDiagnostics); err != nil {
			return nil, err
		}
		stages := parseJSONOr(stagesJSON, []any{})
		stageCount := 0
		if parsedStages, ok := stages.([]any); ok {
			stageCount = len(parsedStages)
		}
		traces = append(traces, map[string]any{
			"id":              id,
			"turn_id":         turnID,
			"session_id":      sessionID,
			"channel":         channel,
			"total_ms":        totalMs,
			"stages":          stages,
			"stage_count":     stageCount,
			"created_at":      createdAt,
			"has_diagnostics": hasDiagnostics != 0,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	total, err := db.NewRouteQueries(store).CountPipelineTraces(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"route_family": "observability_traces",
		"artifact":     "trace_observability_page",
		"fidelity":     "observability_page",
		"traces":       traces,
		"total":        total,
		"limit":        limit,
		"offset":       offset,
	}, nil
}

func ListDelegationOutcomes(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := db.NewRouteQueries(store).ListDelegationOutcomesDetailed(ctx, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	outcomes := make([]map[string]any, 0)
	for rows.Next() {
		var id, turnID, sessionID, taskDesc, pattern, assignedAgentsJSON, createdAt string
		var subtaskCount, durationMs int64
		var success int
		var qualityScore *float64
		if err := rows.Scan(&id, &turnID, &sessionID, &taskDesc, &subtaskCount,
			&pattern, &assignedAgentsJSON, &durationMs, &success, &qualityScore, &createdAt); err != nil {
			return nil, err
		}
		outcome := map[string]any{
			"id":                   id,
			"turn_id":              turnID,
			"session_id":           sessionID,
			"task_description":     taskDesc,
			"subtask_count":        subtaskCount,
			"pattern":              pattern,
			"assigned_agents_json": assignedAgentsJSON,
			"duration_ms":          durationMs,
			"retry_count":          0,
			"success":              success == 1,
			"created_at":           createdAt,
		}
		if qualityScore != nil {
			outcome["quality_score"] = *qualityScore
		}
		outcomes = append(outcomes, outcome)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"outcomes": outcomes}, nil
}

func DelegationStats(ctx context.Context, store *db.Store) (map[string]any, error) {
	rq := db.NewRouteQueries(store)
	total, successful, avgDuration, err := rq.DelegationTotals(ctx)
	if err != nil {
		return nil, err
	}

	avgQuality, err := rq.DelegationAvgQuality(ctx)
	if err != nil {
		return nil, err
	}

	successRate := 0.0
	if total > 0 {
		successRate = float64(successful) / float64(total)
	}
	return map[string]any{
		"total_delegations": total,
		"successful":        successful,
		"success_rate":      successRate,
		"avg_duration_ms":   avgDuration,
		"avg_quality":       avgQuality,
	}, nil
}

func SearchTraces(ctx context.Context, store *db.Store, filter SearchFilter) (map[string]any, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	toolName := strings.TrimSpace(filter.ToolName)
	guardName := strings.TrimSpace(filter.GuardName)
	since := strings.TrimSpace(filter.Since)

	query := `SELECT turn_id, session_id, channel, total_ms, created_at, stages_json, COALESCE(react_trace_json, '')
		FROM pipeline_traces WHERE 1=1`
	args := make([]any, 0, 5)
	if toolName != "" {
		query += ` AND EXISTS (
			SELECT 1 FROM tool_calls tc
			WHERE tc.turn_id = pipeline_traces.turn_id
			  AND tc.tool_name = ?
		)`
		args = append(args, toolName)
	}
	if filter.MinDurationMS > 0 {
		query += ` AND total_ms >= ?`
		args = append(args, filter.MinDurationMS)
	}
	if since != "" {
		query += ` AND created_at >= ?`
		args = append(args, since)
	}
	query += ` ORDER BY created_at DESC`
	if guardName == "" {
		query += ` LIMIT ?`
		args = append(args, limit)
	}

	rows, err := db.NewRouteQueries(store).Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	results := make([]map[string]any, 0)
	for rows.Next() {
		var turnID, sessionID, channel, createdAt, stagesJSON, reactTraceJSON string
		var totalMs int64
		if err := rows.Scan(&turnID, &sessionID, &channel, &totalMs, &createdAt, &stagesJSON, &reactTraceJSON); err != nil {
			return nil, err
		}
		if guardName != "" && !ContainsGuard(stagesJSON, reactTraceJSON, guardName) {
			continue
		}
		results = append(results, map[string]any{
			"turn_id":     turnID,
			"session_id":  sessionID,
			"channel":     channel,
			"total_ms":    totalMs,
			"created_at":  createdAt,
			"stages_json": stagesJSON,
		})
		if len(results) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"route_family": "traces",
		"artifact":     "trace_search_results",
		"fidelity":     "summary_search",
		"results":      results,
		"count":        len(results),
	}, nil
}

func GetTrace(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	row := db.NewRouteQueries(store).GetTraceByTurnID(ctx, turnID)
	var id, tid, channel, stagesJSON, createdAt string
	var totalMs int64
	if err := row.Scan(&id, &tid, &channel, &totalMs, &stagesJSON, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	stages := parseJSONOr(stagesJSON, []any{})
	return map[string]any{
		"route_family": "traces",
		"artifact":     "trace_detail",
		"fidelity":     "detail",
		"id":           id,
		"turn_id":      tid,
		"channel":      channel,
		"total_ms":     totalMs,
		"health":       HealthFromStages(stagesJSON),
		"stages":       stages,
		"created_at":   createdAt,
	}, nil
}

func GetReactTrace(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	row := db.NewRouteQueries(store).GetReactTraceByTurnID(ctx, turnID)
	var id, pipelineTraceID, reactJSON, createdAt string
	if err := row.Scan(&id, &pipelineTraceID, &reactJSON, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	parsed := parseJSONOr(reactJSON, map[string]any{})
	steps := parsed
	if _, ok := parsed.([]any); !ok {
		steps = []any{}
	}
	return map[string]any{
		"route_family":      "traces",
		"artifact":          "react_trace_detail",
		"fidelity":          "detail",
		"id":                id,
		"pipeline_trace_id": pipelineTraceID,
		"react_trace":       parsed,
		"steps":             steps,
		"created_at":        createdAt,
	}, nil
}

func ReplayTrace(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	trace, err := GetTrace(ctx, store, turnID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"turn_id":  trace["turn_id"],
		"replayed": true,
		"trace":    trace,
	}, nil
}

func TraceFlow(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	trace, err := GetTrace(ctx, store, turnID)
	if err != nil {
		return nil, err
	}
	trace["format"] = "flow"
	return trace, nil
}

func parseJSONOr(raw string, fallback any) any {
	var parsed any
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		return fallback
	}
	return parsed
}

func HealthFromStages(stagesJSON string) map[string]any {
	type traceStage struct {
		Outcome any `json:"outcome"`
	}
	var stages []traceStage
	if err := json.Unmarshal([]byte(stagesJSON), &stages); err != nil || len(stages) == 0 {
		return traceHealth("unknown", "no parseable stage outcomes")
	}
	skipped := 0
	for _, stage := range stages {
		switch normalizeTraceOutcome(stage.Outcome) {
		case "ok", "success", "miss":
			continue
		case "skipped", "fallthrough":
			skipped++
		case "error", "failed", "fail", "timeout":
			return traceHealth("negative", "one or more stages failed")
		default:
			return traceHealth("unknown", "unrecognized stage outcome")
		}
	}
	if skipped > 0 {
		return traceHealth("degraded", "one or more stages skipped")
	}
	return traceHealth("positive", "all recorded stages completed successfully")
}

func traceHealth(aggregate, reason string) map[string]any {
	return map[string]any{
		"aggregate": aggregate,
		"evidence":  "pipeline_trace_stages",
		"reason":    reason,
	}
}

func normalizeTraceOutcome(raw any) string {
	switch value := raw.(type) {
	case string:
		return strings.ToLower(strings.TrimSpace(value))
	case map[string]any:
		if _, ok := value["Error"]; ok {
			return "error"
		}
		if _, ok := value["error"]; ok {
			return "error"
		}
	}
	return ""
}

func ContainsGuard(stagesJSON, reactTraceJSON, guardName string) bool {
	needle := strings.ToLower(strings.TrimSpace(guardName))
	if needle == "" {
		return true
	}
	return jsonBlobContainsNeedle(stagesJSON, needle) || jsonBlobContainsNeedle(reactTraceJSON, needle)
}

func jsonBlobContainsNeedle(blob, needle string) bool {
	if strings.TrimSpace(blob) == "" {
		return false
	}
	var parsed any
	if err := json.Unmarshal([]byte(blob), &parsed); err != nil {
		return strings.Contains(strings.ToLower(blob), needle)
	}
	return jsonValueContainsNeedle(parsed, needle)
}

func jsonValueContainsNeedle(v any, needle string) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(strings.ToLower(x), needle)
	case []any:
		for _, item := range x {
			if jsonValueContainsNeedle(item, needle) {
				return true
			}
		}
	case map[string]any:
		for key, item := range x {
			if strings.Contains(strings.ToLower(key), needle) || jsonValueContainsNeedle(item, needle) {
				return true
			}
		}
	}
	return false
}
