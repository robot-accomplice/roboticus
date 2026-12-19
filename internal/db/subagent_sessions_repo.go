package db

import (
	"context"
	"strings"
)

// CreateChildSession inserts a child subagent session linked to its parent session and tool call.
func (r *SessionRepository) CreateChildSession(ctx context.Context, id, agentID, scopeKey, parentSessionID, parentToolCallID, model string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, model, parent_session_id, parent_tool_call_id, non_interactive)
		 VALUES (?, ?, ?, ?, ?, ?, 1)`,
		id, strings.TrimSpace(agentID), strings.TrimSpace(scopeKey), strings.TrimSpace(model),
		strings.TrimSpace(parentSessionID), strings.TrimSpace(parentToolCallID),
	)
	return err
}

// RecordSubtaskOutcome updates one delegation outcome row and logs a task event for a finished subtask.
func (r *SubagentOrchestrationRepository) RecordSubtaskOutcome(
	ctx context.Context,
	workflowID, outcomeID, subagentName, status, summary, errMsg string,
	durationMs int64,
	childSessionID, model string,
	turnsUsed, toolCalls int,
) error {
	if err := r.outcomes.UpdateOutcome(ctx, outcomeID, status, strings.TrimSpace(summary), strings.TrimSpace(errMsg), durationMs); err != nil {
		return err
	}
	return r.appendWorkflowEvent(ctx, workflowID, subagentName, "subtask_"+status, map[string]any{
		"outcome_id":       outcomeID,
		"subagent":         subagentName,
		"status":           status,
		"child_session_id": childSessionID,
		"model":            model,
		"turns_used":       turnsUsed,
		"tool_calls":       toolCalls,
		"duration_ms":      durationMs,
		"error":            strings.TrimSpace(errMsg),
	})
}

// FinalizeWorkflowStatus sets the workflow task row to a terminal status without overwriting
// individual subtask outcomes already recorded by RecordSubtaskOutcome.
func (r *SubagentOrchestrationRepository) FinalizeWorkflowStatus(ctx context.Context, workflowID, status, summary string) error {
	if _, err := r.q.ExecContext(ctx,
		`UPDATE tasks SET status = ?, updated_at = datetime('now') WHERE id = ?`,
		status, workflowID,
	); err != nil {
		return err
	}
	return r.appendWorkflowEvent(ctx, workflowID, "", "workflow_"+status, map[string]any{
		"summary": strings.TrimSpace(summary),
	})
}
