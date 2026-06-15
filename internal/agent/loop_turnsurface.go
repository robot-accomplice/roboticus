// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func singleInspectionRoot(session *Session) string {
	if session == nil {
		return ""
	}
	roots := session.InspectionTargetRoots()
	if len(roots) != 1 {
		return ""
	}
	return strings.TrimSpace(roots[0])
}

func (l *Loop) terminateReadOnlyExploration(ctx context.Context, session *Session, tc llm.ToolCall) {
	streak := l.currentReadOnlyExplorationStreak()
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("loop_terminated", "error",
			"terminated exploratory read-only tool churn",
			"The framework stopped repeated read-only exploration because the turn was not making execution progress.",
			map[string]any{
				"reason_code":         "exploratory_tool_churn",
				"tool_name":           tc.Function.Name,
				"operation_class":     string(agenttools.OperationClassForName(tc.Function.Name)),
				"exploration_streak":  streak,
				"repeat_threshold":    max(1, l.config.MaxReadOnlyExploration),
				"task_intent":         session.TaskIntent(),
				"task_planned_action": session.TaskPlannedAction(),
			},
		)
		obs.SetSummaryField("termination_cause", "exploratory_tool_churn")
		obs.SetSummaryField("primary_diagnosis", "exploratory_tool_churn")
	}
	l.terminate("loop terminated: exploratory read-only tool churn")
	session.AddAssistantMessage(
		"I stopped because this direct execution turn kept gathering context without taking action. The framework treated that as exploratory churn instead of continuing to spend tool calls.",
		nil,
	)
}

func (l *Loop) failedToolCallCount(callKey string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failedCalls[callKey]
}

// priorFailedSourceCount returns how many times this web-read call's normalized
// source already failed permanently in earlier turns of the session. The count
// is DB-rehydrated by the pipeline at turn start (the per-turn loop cannot see
// cross-turn repeats on its own). Returns 0 for non-web tools, calls with no
// resolvable source, or sources with no prior permanent failures.
func priorFailedSourceCount(session *Session, toolName, args string) int {
	if session == nil {
		return 0
	}
	prior := session.PriorFailedSources()
	if len(prior) == 0 {
		return 0
	}
	fingerprint, ok := agenttools.WebSourceFingerprint(toolName, args)
	if !ok {
		return 0
	}
	return prior[fingerprint]
}

func (l *Loop) suppressDuplicateFailedToolCall(ctx context.Context, session *Session, tc llm.ToolCall, failCount int) {
	l.resetReadOnlyExploration()
	output := fmt.Sprintf("[Tool %s suppressed]: This call was already attempted and failed %d times", tc.Function.Name, failCount)
	l.addToolResultAndRecord(ctx, session, tc, tc.Function.Name, tc.Function.Arguments, output, "suppressed", true, 0)
	log.Warn().Str("tool", tc.Function.Name).Int("failures", failCount).Msg("suppressing duplicate failed tool call")
}

func toolAllowedForTurnSurface(session *Session, toolName string) bool {
	if session == nil {
		return true
	}
	selected := session.SelectedToolDefs()
	if selected == nil {
		return true
	}
	normalized := strings.TrimSpace(toolName)
	if normalized == "" {
		return false
	}
	for _, def := range selected {
		if strings.EqualFold(strings.TrimSpace(def.Function.Name), normalized) {
			return true
		}
	}
	return false
}

func selectedToolNamesForTurnSurface(session *Session) []string {
	if session == nil {
		return nil
	}
	selected := session.SelectedToolDefs()
	names := make([]string, 0, len(selected))
	for _, def := range selected {
		if name := strings.TrimSpace(def.Function.Name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func constrainRequestToolsForArtifactWritePhase(session *Session, req *llm.Request) (string, bool) {
	if session == nil || req == nil {
		return "", false
	}
	if len(session.ExpectedArtifactPaths()) == 0 || !sessionRequiresArtifactWriteEvidence(session) {
		return "", false
	}
	sourceURLs := session.ExpectedSourceURLs()
	sourceEvidenceComplete := len(sourceURLs) == 0 || hasSuccessfulWebReadToolMessage(session)
	if !sourceEvidenceComplete || hasSuccessfulArtifactWriteToolMessage(session) {
		return "", false
	}
	writeTools := make([]llm.ToolDef, 0, len(req.Tools))
	for _, def := range req.Tools {
		if agenttools.WritesPersistentArtifact(strings.TrimSpace(def.Function.Name)) {
			writeTools = append(writeTools, def)
		}
	}
	if len(writeTools) == 0 || len(writeTools) == len(req.Tools) {
		return "", false
	}
	req.Tools = writeTools
	if len(sourceURLs) > 0 {
		return "Source-read evidence has already been collected for this web-sourced artifact turn. The next valid action is a selected artifact-write tool call that produces typed artifact_write proof; final prose alone does not close this turn.", true
	}
	return "This artifact-authoring turn has a known destination path. The next valid action is a selected artifact-write tool call that produces typed artifact_write proof; final prose alone does not close this turn.", true
}

func sessionRequiresArtifactWriteEvidence(session *Session) bool {
	if session == nil {
		return false
	}
	for _, required := range session.RequiredActionEvidence() {
		if strings.TrimSpace(required) == string(agenttools.OperationArtifactWrite) {
			return true
		}
	}
	return false
}

func selectedArtifactWriteToolNamesForTurnSurface(session *Session) string {
	names := selectedToolNamesForTurnSurface(session)
	selected := make([]string, 0, len(names))
	for _, name := range names {
		if agenttools.WritesPersistentArtifact(name) {
			selected = append(selected, name)
		}
	}
	return strings.Join(selected, " or ")
}

func selectedWebReadToolNamesForTurnSurface(session *Session) string {
	names := selectedToolNamesForTurnSurface(session)
	selected := make([]string, 0, len(names))
	for _, name := range names {
		if agenttools.OperationClassForName(name) == agenttools.OperationWebRead {
			selected = append(selected, name)
		}
	}
	return strings.Join(selected, " or ")
}

func shouldBlockArtifactWriteBeforeSourceRead(session *Session, toolName string) bool {
	if session == nil || !agenttools.WritesPersistentArtifact(toolName) {
		return false
	}
	if len(session.ExpectedSourceURLs()) == 0 || len(session.ExpectedArtifactPaths()) == 0 {
		return false
	}
	return !hasSuccessfulWebReadToolMessage(session)
}

func shouldBlockRedundantSourceReadForArtifactWrite(session *Session, toolName string) bool {
	if session == nil || agenttools.OperationClassForName(toolName) != agenttools.OperationWebRead {
		return false
	}
	if len(session.ExpectedSourceURLs()) == 0 || len(session.ExpectedArtifactPaths()) == 0 {
		return false
	}
	if hasSuccessfulArtifactWriteToolMessage(session) {
		return false
	}
	return hasSuccessfulWebReadToolMessage(session)
}

func hasSuccessfulWebReadToolMessage(session *Session) bool {
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			continue
		}
		if !toolMessageLooksFailed(msg.Content) && strings.TrimSpace(msg.Content) != "" {
			return true
		}
	}
	return false
}

func hasSuccessfulArtifactWriteToolMessage(session *Session) bool {
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || !agenttools.WritesPersistentArtifact(msg.Name) {
			continue
		}
		if !toolMessageLooksFailed(msg.Content) && strings.Contains(msg.Content, `"proof_type":"artifact_write"`) {
			return true
		}
	}
	return false
}

func toolMessageLooksFailed(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	return strings.HasPrefix(lower, "error:") ||
		strings.Contains(lower, " rejected]:") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "access denied")
}
