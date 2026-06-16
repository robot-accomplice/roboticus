// Code organization: part of package pipeline, split from guard_retry.go (~500-line cap).
package pipeline

import (
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

func shouldDiscardRejectedAssistantForRetry(policy RetryPolicy, result ApplyResult, guardCtx *GuardContext) bool {
	if !policy.PreserveChain {
		return true
	}
	if guardCtx == nil || len(guardCtx.RequiredActionEvidence) == 0 {
		return false
	}
	reason := strings.ToLower(strings.TrimSpace(result.RetryReason))
	if strings.Contains(reason, "without") &&
		(strings.Contains(reason, "evidence") || strings.Contains(reason, "proof")) {
		return true
	}
	for _, violation := range result.Violations {
		name := strings.TrimSpace(strings.SplitN(violation, ":", 2)[0])
		switch name {
		case "task_deferral", "execution_truth":
			return true
		}
	}
	return false
}

// violationsWarrantForcedToolCall reports whether a guard rejection was an
// action narrated without tool evidence — the case a tool_choice=required retry
// fixes (the model must actually call a tool, not describe one). Keyed on the
// guard names that mean exactly that.
func violationsWarrantForcedToolCall(violations []string) bool {
	for _, violation := range violations {
		name := strings.TrimSpace(strings.SplitN(violation, ":", 2)[0])
		if name == "task_deferral" || name == "execution_truth" {
			return true
		}
	}
	return false
}

func retryInstructionForGuardResult(violations []string, reason string, guardCtx *GuardContext) string {
	for _, violation := range violations {
		name := strings.TrimSpace(strings.SplitN(violation, ":", 2)[0])
		switch name {
		case "named_topic_continuity":
			if instruction := namedTopicContinuityRetryInstruction(guardCtx); instruction != "" {
				return instruction
			}
		case "task_deferral":
			if taskDeferralNeedsArtifactWriteRetry(reason, guardCtx) {
				return artifactWriteRetryInstruction(guardCtx)
			}
			if instruction := liveWebEvidenceRetryInstruction(reason, guardCtx); instruction != "" {
				return instruction
			}
			if instruction := schedulerInventoryRetryInstruction(reason, guardCtx); instruction != "" {
				return instruction
			}
		case "execution_truth":
			if executionTruthNeedsArtifactWriteRetry(reason, guardCtx) {
				return artifactWriteRetryInstruction(guardCtx)
			}
			if strings.TrimSpace(reason) == "claimed memory or policy persistence without persistence tool evidence" {
				return memoryPersistenceRetryInstruction(guardCtx)
			}
			if executionTruthNeedsMemoryBackedActionRetry(reason, guardCtx) {
				return memoryBackedActionRetryInstruction(guardCtx)
			}
		}
	}
	return retryInstructionForViolations(violations)
}

func memoryBackedActionRetryInstruction(guardCtx *GuardContext) string {
	tools := selectedMemoryActionTools(guardCtx)
	if tools == "" {
		tools = "a selected memory, runtime, or task-inspection tool"
	}
	return "This is a memory-backed proactive-action turn. Continue by calling " + tools +
		" and finalize only from observed tool output or injected memory evidence. If native tool calling is unavailable, emit only the JSON fallback tool_call block for the selected tool. If no relevant evidence exists or access is blocked, report that concrete blocker. Do not say you searched, inspected, recalled, found, recorded, saved, stored, persisted, or remembered anything until matching tool evidence exists, and do not substitute generic autonomy disclaimers or possible-action lists for observed evidence."
}

func memoryPersistenceRetryInstruction(_ *GuardContext) string {
	return "Revise without claiming durable memory, policy, or feedback persistence unless a selected persistence tool succeeded in this turn. If no persistence tool succeeded, say only what was observed and what remains possible; do not say feedback was recorded, saved, stored, persisted, or remembered."
}

func schedulerInventoryRetryInstruction(reason string, guardCtx *GuardContext) string {
	if guardCtx == nil || strings.TrimSpace(reason) == "" {
		return ""
	}
	lowerReason := strings.ToLower(reason)
	if !strings.Contains(lowerReason, "future action") &&
		!strings.Contains(lowerReason, "scheduler inventory") {
		return ""
	}
	prior := strings.ToLower(strings.Join(guardCtx.PriorAssistantMessages, "\n"))
	if !containsAnyMarker(prior, []string{"cron job", "cron jobs", "schedule"}) {
		return ""
	}
	return "Answer from the observed cron inventory already present in this conversation. Compare the job names, schedules, task payloads, and the per-job last_run / last_status / next_run that were already listed. Report each job's real execution status — including when it last ran (or that it has not run) and any failures — rather than assuming a job is working from its configuration. Do not claim jobs are 'functioning as designed' without execution evidence, do not say you will investigate later, do not invent new cron jobs or script paths, and do not ask for confirmation unless a concrete required field is missing."
}

func namedTopicContinuityRetryInstruction(guardCtx *GuardContext) string {
	if guardCtx == nil || len(guardCtx.NamedTopicAnchors) == 0 {
		return ""
	}
	return "Use the explicit named current-session topic anchor(s): " +
		strings.Join(guardCtx.NamedTopicAnchors, ", ") +
		". When the user asks to return to the original or narrowed topic, preserve these anchor names and treat broader earlier brainstorm summaries as background."
}

func retryInstructionForViolations(violations []string) string {
	for _, violation := range violations {
		name := strings.TrimSpace(strings.SplitN(violation, ":", 2)[0])
		if directive := GetRetryDirective(name); directive != nil && strings.TrimSpace(directive.Instruction) != "" {
			return directive.Instruction
		}
	}
	return "Please revise."
}

func taskDeferralNeedsArtifactWriteRetry(reason string, guardCtx *GuardContext) bool {
	if guardCtx == nil {
		return false
	}
	if strings.TrimSpace(reason) != "action-bearing turn finalized without action-specific tool evidence or concrete block" {
		return false
	}
	return persistentArtifactProofRequired(guardCtx.UserPrompt) || strings.TrimSpace(guardCtx.DestinationRoot) != ""
}

func executionTruthNeedsArtifactWriteRetry(reason string, guardCtx *GuardContext) bool {
	if guardCtx == nil {
		return false
	}
	switch strings.TrimSpace(reason) {
	case "claimed persistent artifact creation without artifact-writing tool evidence",
		"claimed persistent artifact creation outside the requested destination root",
		"artifact-write proof omitted required content anchor",
		"web-sourced artifact turn finalized without successful source-read evidence",
		"artifact-writing turn finalized without artifact-write attempt or concrete blocker":
		return true
	default:
		return false
	}
}

func executionTruthNeedsMemoryBackedActionRetry(reason string, guardCtx *GuardContext) bool {
	return guardCtx != nil &&
		strings.TrimSpace(reason) == "memory-backed proactive action finalized without memory evidence, concrete blocker, or necessary question"
}

func liveWebEvidenceRetryInstruction(reason string, guardCtx *GuardContext) string {
	if guardCtx == nil || requestedActionClass(guardCtx) != agenttools.OperationWebRead {
		return ""
	}
	if !strings.Contains(strings.ToLower(reason), "action-specific tool evidence") {
		return ""
	}
	sourceTools := selectedSourceReadTools(guardCtx)
	if sourceTools == "" {
		sourceTools = "the selected web-read tool"
	}
	return "This turn requires live web evidence. Call " + sourceTools +
		" before finalizing. If live web access cannot be performed, report the exact missing tool, policy, sandbox, provider, or network result that blocked it. Do not answer from memory or generic knowledge."
}

func artifactWriteRetryInstruction(guardCtx *GuardContext) string {
	tools := selectedArtifactWriteTools(guardCtx)
	if tools == "" {
		tools = "the selected artifact-writing tool"
	}
	expectedPaths := expectedArtifactPathsForRetry(guardCtx)
	pathInstruction := ""
	if len(expectedPaths) > 0 {
		pathInstruction = " Use the exact operator-specified destination path " + strings.Join(expectedPaths, " or ") + "; do not add, remove, absolutize, or rewrite path segments."
	}
	contentPhrases := ExpectedArtifactContentPhrases(guardCtx.UserPrompt)
	contentInstruction := ""
	if len(contentPhrases) > 0 {
		contentInstruction = " Preserve the exact required content phrase(s): " + strings.Join(contentPhrases, "; ") + "."
	}
	sourceInstruction := artifactSourceReadRetryInstruction(guardCtx)
	return "This is an artifact-writing turn. Continue by calling " + tools +
		" and finalize only from the resulting artifact-write proof. If the write cannot be performed, report the exact missing tool, policy, sandbox, provider, or filesystem result that blocked it. Do not claim the artifact exists without artifact-write evidence." +
		sourceInstruction +
		pathInstruction +
		contentInstruction
}

func artifactSourceReadRetryInstruction(guardCtx *GuardContext) string {
	if guardCtx == nil || !webSourcedArtifactEvidenceRequired(guardCtx) {
		return ""
	}
	sourceTools := selectedSourceReadTools(guardCtx)
	if sourceTools == "" {
		sourceTools = "the selected source-read tool"
	}
	urls := ExpectedSourceURLs(guardCtx.UserPrompt)
	urlInstruction := ""
	if len(urls) > 0 {
		urlInstruction = " with the exact URL " + strings.Join(urls, " or ")
	}
	return " Before writing, call " + sourceTools + urlInstruction + " and use only successful source-read output as source evidence."
}

func selectedSourceReadTools(guardCtx *GuardContext) string {
	if guardCtx == nil {
		return ""
	}
	names := make([]string, 0, len(guardCtx.SelectedToolNames))
	seen := map[string]bool{}
	for _, name := range guardCtx.SelectedToolNames {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || agenttools.OperationClassForName(trimmed) != agenttools.OperationWebRead {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, trimmed)
	}
	return strings.Join(names, " or ")
}

func selectedArtifactWriteTools(guardCtx *GuardContext) string {
	if guardCtx == nil {
		return ""
	}
	names := make([]string, 0, len(guardCtx.SelectedToolNames))
	seen := map[string]bool{}
	for _, name := range guardCtx.SelectedToolNames {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || !agenttools.WritesPersistentArtifact(trimmed) {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, trimmed)
	}
	return strings.Join(names, " or ")
}

func selectedMemoryActionTools(guardCtx *GuardContext) string {
	if guardCtx == nil {
		return ""
	}
	allowed := map[agenttools.OperationClass]bool{
		agenttools.OperationMemoryRead:         true,
		agenttools.OperationRuntimeContextRead: true,
		agenttools.OperationTaskInspection:     true,
	}
	names := make([]string, 0, len(guardCtx.SelectedToolNames))
	seen := map[string]bool{}
	for _, name := range guardCtx.SelectedToolNames {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || !allowed[agenttools.OperationClassForName(trimmed)] {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		names = append(names, trimmed)
	}
	return strings.Join(names, " or ")
}

func expectedArtifactPathsForRetry(guardCtx *GuardContext) []string {
	if guardCtx == nil {
		return nil
	}
	seen := map[string]bool{}
	var paths []string
	for _, spec := range ParseExpectedArtifactSpecs(guardCtx.UserPrompt) {
		path := strings.TrimSpace(spec.Path)
		if path == "" {
			continue
		}
		key := strings.ToLower(path)
		if seen[key] {
			continue
		}
		seen[key] = true
		paths = append(paths, path)
	}
	for _, match := range artifactPathMentionRE.FindAllStringSubmatch(guardCtx.UserPrompt, -1) {
		if len(match) < 2 {
			continue
		}
		path := strings.TrimSpace(match[1])
		if path == "" {
			continue
		}
		key := strings.ToLower(path)
		if seen[key] {
			continue
		}
		seen[key] = true
		paths = append(paths, path)
	}
	return paths
}

func applyGuardChainWithOptionalContext(guards *GuardChain, content string, guardCtx *GuardContext) ApplyResult {
	if guards == nil || guards.Len() == 0 {
		return ApplyResult{Content: content}
	}
	if guardCtx != nil {
		return guards.ApplyFullWithContext(content, guardCtx)
	}
	return guards.ApplyFull(content)
}

// evidenceProjectionContext clones a guard context for re-validating
// framework-projected evidence content, so provenance-sensitive guards (the
// raw-echo check) can distinguish projected evidence from model output.
func evidenceProjectionContext(ctx *GuardContext) *GuardContext {
	if ctx == nil {
		return nil
	}
	clone := *ctx
	clone.EvidenceProjectionPass = true
	return &clone
}
