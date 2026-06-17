// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func routeForInferenceOutcome(requestModel, provider, responseModel string) string {
	model := strings.TrimSpace(responseModel)
	if model == "" {
		model = strings.TrimSpace(requestModel)
	}
	provider = strings.TrimSpace(provider)
	switch {
	case provider != "" && model != "":
		return provider + "/" + model
	case model != "":
		return model
	default:
		return "unknown"
	}
}

func toolResultCount(session *Session) int {
	if session == nil {
		return 0
	}
	count := 0
	for _, msg := range session.Messages() {
		if msg.Role == "tool" {
			count++
		}
	}
	return count
}

func responseSkeleton(content string, placeholderOnly bool) string {
	if placeholderOnly {
		return "placeholder"
	}
	trimmed := strings.ToLower(strings.TrimSpace(content))
	if trimmed == "" {
		return "empty"
	}
	var b strings.Builder
	lastSpace := false
	for _, r := range trimmed {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastSpace = false
		case r == ' ' || r == '\n' || r == '\t' || r == '\r':
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
		if b.Len() >= 160 {
			break
		}
	}
	skeleton := strings.TrimSpace(b.String())
	if skeleton == "" {
		return "empty"
	}
	return skeleton
}

func (l *Loop) detectSameRouteNoProgress(route string, resp *llm.Response, placeholderOnly bool, toolResultsSeen int) bool {
	threshold := l.config.MaxSameRouteNoProgress
	if threshold <= 0 {
		return false
	}
	if resp == nil || len(resp.ToolCalls) > 0 {
		l.mu.Lock()
		l.lastNoProgress = recentInferenceOutcome{}
		l.mu.Unlock()
		return false
	}
	current := recentInferenceOutcome{
		route:           route,
		skeleton:        responseSkeleton(resp.Content, placeholderOnly),
		placeholderOnly: placeholderOnly,
		toolResultsSeen: toolResultsSeen,
		streak:          1,
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lastNoProgress.route == current.route &&
		l.lastNoProgress.skeleton == current.skeleton &&
		l.lastNoProgress.toolResultsSeen == current.toolResultsSeen {
		current.streak = l.lastNoProgress.streak + 1
	}
	l.lastNoProgress = current
	return current.streak >= threshold
}

func (l *Loop) shouldTerminateReadOnlyExploration(session *Session, toolName string) bool {
	if !isDirectExecutionTurn(session) {
		return false
	}
	if !agenttools.IsReadOnlyExploration(toolName) {
		return false
	}
	threshold := l.config.MaxReadOnlyExploration
	if threshold <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.readOnlyExplorationStreak >= threshold
}

func (l *Loop) noteToolOutcome(session *Session, toolName string, result *agenttools.Result) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case agenttools.MakesExecutionProgress(toolName):
		l.readOnlyExplorationStreak = 0
	case inspectionEvidenceCountsAsProgress(session, toolName, result):
		l.readOnlyExplorationStreak = 0
	case agenttools.IsReadOnlyExploration(toolName):
		l.readOnlyExplorationStreak++
	default:
		l.readOnlyExplorationStreak = 0
	}
}

func inspectionEvidenceCountsAsProgress(session *Session, toolName string, result *agenttools.Result) bool {
	if session == nil || result == nil {
		return false
	}
	if !turnProfileCountsReadOnlyEvidenceAsProgress(session.TurnToolProfile()) &&
		len(session.InspectionTargetRoots()) == 0 &&
		strings.TrimSpace(session.InspectionTargetSummary()) == "" {
		return false
	}
	switch agenttools.OperationClassForName(toolName) {
	case agenttools.OperationWorkspaceInspect:
		if proof, ok := agenttools.ParseInspectionProof(result.Metadata); ok {
			return proof.Count > 0 && !proof.Empty
		}
	case agenttools.OperationArtifactRead:
		if proof, ok := agenttools.ParseArtifactReadProof(result.Metadata); ok {
			return proof.Bytes > 0 ||
				strings.TrimSpace(proof.Content) != "" ||
				strings.TrimSpace(proof.ContentPreview) != ""
		}
	}
	return false
}

func turnProfileCountsReadOnlyEvidenceAsProgress(profile string) bool {
	switch strings.TrimSpace(profile) {
	case "focused_inspection", "focused_analysis_authoring", "focused_source_code":
		return true
	default:
		return false
	}
}

func (l *Loop) resetReadOnlyExploration() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.readOnlyExplorationStreak = 0
}

func (l *Loop) currentReadOnlyExplorationStreak() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.readOnlyExplorationStreak
}

func isDirectExecutionTurn(session *Session) bool {
	if session == nil {
		return false
	}
	if strings.TrimSpace(session.TaskPlannedAction()) != "execute_directly" {
		return false
	}
	switch strings.TrimSpace(session.TaskIntent()) {
	case "task", "code":
		return true
	default:
		return false
	}
}

// detectLoop checks if the same tool+params has been called repeatedly.
func (l *Loop) detectLoop(toolName, params string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	call := recentCall{tool: toolName, params: params}
	l.recentCalls = append(l.recentCalls, call)

	// Keep only the window.
	if len(l.recentCalls) > l.config.LoopWindow {
		l.recentCalls = l.recentCalls[len(l.recentCalls)-l.config.LoopWindow:]
	}

	// All entries in window must match for loop detection.
	if len(l.recentCalls) < l.config.LoopWindow {
		return false
	}

	first := l.recentCalls[0]
	for _, c := range l.recentCalls[1:] {
		if c.tool != first.tool || c.params != first.params {
			return false
		}
	}
	return true
}

func (l *Loop) recordToolExecution(ctx context.Context, rec ToolExecutionRecord) {
	if rec.ToolName == "" {
		return
	}
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.IncrementSummaryCounter("tool_call_count", 1)
		obs.RecordEvent("tool_call_finished", rec.Status,
			"tool execution recorded",
			"A tool call finished for this turn.",
			map[string]any{
				"tool_call_id": rec.ToolCallID,
				"tool_name":    rec.ToolName,
				"status":       rec.Status,
				"duration_ms":  rec.DurationMs,
			},
		)
	}
	if l.recorder == nil {
		return
	}
	if err := l.recorder.RecordToolExecution(ctx, rec); err != nil {
		log.Warn().Err(err).Str("tool", rec.ToolName).Str("turn", rec.TurnID).Msg("failed to persist tool execution record")
	}
}

func (l *Loop) addToolResultAndRecord(ctx context.Context, session *Session, tc llm.ToolCall, toolName, input, output, status string, isError bool, durationMs int64) {
	session.AddToolResult(tc.ID, toolName, output, isError)
	l.recordToolExecution(ctx, ToolExecutionRecord{
		TurnID:     core.TurnIDFromCtx(ctx),
		ToolCallID: tc.ID,
		ToolName:   toolName,
		Input:      input,
		Output:     output,
		Status:     status,
		DurationMs: durationMs,
	})
}
