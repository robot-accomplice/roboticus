// Code organization: part of package pipeline, split from post_turn.go (~500-line cap).
package posturn

import (
	"context"
	"strings"
	"time"

	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/trace"
)

func episodeMemoryDisposition(summary *agentmemory.EpisodeSummary) (importance int, memoryState, stateReason string) {
	if summary == nil {
		return 1, "stale", "empty episode summary"
	}
	outcome := strings.ToLower(strings.TrimSpace(summary.Outcome))
	if outcome == "failure" || outcome == "partial" || len(summary.GuardViolations) > 0 {
		return 2, "stale", "non-reinforcing episode outcome"
	}
	return 8, "active", ""
}

func (in Ingestor) loadReflectionTurnStatus(ctx context.Context, turnID string) string {
	if in.Store == nil || strings.TrimSpace(turnID) == "" {
		return ""
	}
	var status string
	if err := in.Store.QueryRowContext(ctx,
		`SELECT COALESCE(status, '')
		   FROM turn_diagnostics
		  WHERE turn_id = ?
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
		turnID,
	).Scan(&status); err != nil {
		return ""
	}
	return strings.TrimSpace(status)
}

func (in Ingestor) loadReflectionToolEvents(ctx context.Context, turnID string) ([]agentmemory.ToolEvent, []string) {
	if in.Store == nil || strings.TrimSpace(turnID) == "" {
		return nil, nil
	}
	rows, err := in.Store.QueryContext(ctx,
		`SELECT tool_name, status, COALESCE(output, ''), COALESCE(duration_ms, 0)
		   FROM tool_calls
		  WHERE turn_id = ?
		  ORDER BY created_at ASC, rowid ASC`,
		turnID,
	)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = rows.Close() }()

	var toolEvents []agentmemory.ToolEvent
	var errorMessages []string
	for rows.Next() {
		var name, status, output string
		var durationMs int64
		if err := rows.Scan(&name, &status, &output, &durationMs); err != nil {
			continue
		}
		success := strings.EqualFold(strings.TrimSpace(status), "success")
		if !success {
			if msg := strings.TrimSpace(output); msg != "" {
				errorMessages = append(errorMessages, msg)
			}
		}
		toolEvents = append(toolEvents, agentmemory.ToolEvent{
			ToolName: strings.TrimSpace(name),
			Success:  success,
			Duration: time.Duration(durationMs) * time.Millisecond,
		})
	}
	return toolEvents, errorMessages
}

func inferReflectionToolEvents(msgs []llm.Message) ([]agentmemory.ToolEvent, []string) {
	var toolEvents []agentmemory.ToolEvent
	var errorMessages []string
	for i, msg := range msgs {
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}
		for _, tc := range msg.ToolCalls {
			success := true
			if i+1 < len(msgs) && msgs[i+1].Role == "tool" {
				result := strings.ToLower(msgs[i+1].Content)
				if strings.HasPrefix(result, "error") || strings.HasPrefix(result, "failed") ||
					strings.HasPrefix(result, `{"error`) {
					success = false
					errorMessages = append(errorMessages, strings.TrimSpace(msgs[i+1].Content))
				}
			}
			toolEvents = append(toolEvents, agentmemory.ToolEvent{
				ToolName: tc.Function.Name,
				Success:  success,
			})
		}
	}
	return toolEvents, errorMessages
}

func (in Ingestor) loadReflectionTurnDuration(ctx context.Context, turnID string, toolEvents []agentmemory.ToolEvent) time.Duration {
	if in.Store != nil && strings.TrimSpace(turnID) != "" {
		var totalMs int64
		err := in.Store.QueryRowContext(ctx,
			`SELECT total_ms
			   FROM pipeline_traces
			  WHERE turn_id = ?
			  ORDER BY created_at DESC, rowid DESC
			  LIMIT 1`,
			turnID,
		).Scan(&totalMs)
		if err == nil && totalMs > 0 {
			return time.Duration(totalMs) * time.Millisecond
		}
	}
	var sum time.Duration
	for _, te := range toolEvents {
		sum += te.Duration
	}
	return sum
}

func (in Ingestor) loadReflectionInferenceArtifacts(ctx context.Context, turnID string) (string, *trace.InferenceParams) {
	if in.Store == nil || strings.TrimSpace(turnID) == "" {
		return "", nil
	}
	var selectedModel string
	_ = in.Store.QueryRowContext(ctx,
		`SELECT selected_model
		   FROM model_selection_events
		  WHERE turn_id = ?
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
		turnID,
	).Scan(&selectedModel)

	var raw string
	err := in.Store.QueryRowContext(ctx,
		`SELECT COALESCE(inference_params_json, '')
		   FROM pipeline_traces
		  WHERE turn_id = ?
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
		turnID,
	).Scan(&raw)
	if err != nil || strings.TrimSpace(raw) == "" {
		return strings.TrimSpace(selectedModel), nil
	}
	params, err := trace.ParseInferenceParams(raw)
	if err != nil {
		return strings.TrimSpace(selectedModel), nil
	}
	if strings.TrimSpace(selectedModel) == "" {
		if params.ModelActual != "" {
			selectedModel = params.ModelActual
		} else if params.ModelRequested != "" {
			selectedModel = params.ModelRequested
		}
	}
	return strings.TrimSpace(selectedModel), params
}

func reflectionReactTurns(params *trace.InferenceParams) int {
	if params == nil || params.ReactTurns < 0 {
		return 0
	}
	return params.ReactTurns
}

func reflectionGuardViolations(params *trace.InferenceParams) []string {
	if params == nil || len(params.GuardViolations) == 0 {
		return nil
	}
	return append([]string(nil), params.GuardViolations...)
}
