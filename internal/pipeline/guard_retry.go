package pipeline

import (
	"context"
	"fmt"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// RetryPolicy controls guard-triggered re-inference behavior.
type RetryPolicy struct {
	MaxRetries     int  // Maximum retry attempts (default 2)
	InjectReason   bool // Append guard rejection reason to next prompt
	PreserveChain  bool // Carry forward rejected response as context
	ErrorOnExhaust bool // Return ErrGuardExhausted when last attempt still asks for retry
}

// DefaultRetryPolicy returns the standard retry policy.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxRetries:     2,
		InjectReason:   true,
		PreserveChain:  true,
		ErrorOnExhaust: true,
	}
}

// RetryDirective provides per-guard retry instructions (Wave 8, #73-74).
type RetryDirective struct {
	GuardName   string // Name of the guard that triggered the retry
	TokenBudget int    // Max tokens for the retry attempt (0 = use default)
	Instruction string // Specific instruction appended to the retry prompt
}

// guardRetryDirectives maps guard names to their specific retry directives.
var guardRetryDirectives = map[string]RetryDirective{
	"literary_quote_retry": {
		GuardName:   "literary_quote_retry",
		TokenBudget: 1024,
		Instruction: "Do not narrate or quote literary passages. Provide direct factual information instead.",
	},
	"perspective": {
		GuardName:   "perspective",
		TokenBudget: 0,
		Instruction: "Do not narrate user actions in first person. Respond from your own perspective only.",
	},
	"non_repetition_v2": {
		GuardName:   "non_repetition_v2",
		TokenBudget: 0,
		Instruction: "Your previous response was too similar to an earlier message. Provide fresh, original content.",
	},
	"execution_truth": {
		GuardName:   "execution_truth",
		TokenBudget: 0,
		Instruction: "Only claim tool execution if you actually called a tool. Check your tool results.",
	},
	"code_audit_evidence_order": {
		GuardName:   "code_audit_evidence_order",
		TokenBudget: 0,
		Instruction: "For code audits, choose implementation evidence first: source directories, documentation, tests, and configuration. Do not choose .git, generated artifacts, caches, tool state, or hidden integration directories first unless the user explicitly asked for history or tooling behavior.",
	},
	"financial_action_truth": {
		GuardName:   "financial_action_truth",
		TokenBudget: 512,
		Instruction: "Do not claim financial actions unless a financial tool was executed and returned results.",
	},
	"action_verification": {
		GuardName:   "action_verification",
		TokenBudget: 512,
		Instruction: "Cross-reference your financial claims against actual tool execution results.",
	},
	"clarification_deflection": {
		GuardName:   "clarification_deflection",
		TokenBudget: 0,
		Instruction: "Do not ask the user to restate context that is already present in the conversation. Answer directly from the available context unless a truly missing detail blocks progress.",
	},
	"task_deferral": {
		GuardName:   "task_deferral",
		TokenBudget: 0,
		Instruction: "Perform the requested action with the selected tools now. If execution is genuinely blocked, report the exact tool, policy, sandbox, or provider result that blocked it. Do not ask for confirmation unless a required input is actually missing.",
	},
	"output_contract": {
		GuardName:   "output_contract",
		TokenBudget: 0,
		Instruction: "Return the requested output shape exactly. Do not add preface, explanation, bullets, or extra sentences unless the user requested them.",
	},
	"internal_protocol": {
		GuardName:   "internal_protocol",
		TokenBudget: 0,
		Instruction: "Do not quote or expose internal framework continuation labels. Execute the user's pending action from the available conversation and tool context, or report the exact blocker with evidence.",
	},
}

// GetRetryDirective returns the retry directive for a guard, or nil if none exists.
func GetRetryDirective(guardName string) *RetryDirective {
	if d, ok := guardRetryDirectives[guardName]; ok {
		return &d
	}
	return nil
}

// retryWithGuardsResume runs the guard chain starting at resumeIndex,
// skipping guards that have already been checked in a prior pass.
func retryWithGuardsResume(
	guards *GuardChain,
	content string,
	ctx *GuardContext,
	resumeIndex int,
) ApplyResult {
	result := ApplyResult{Content: content}
	for i := resumeIndex; i < len(guards.guards); i++ {
		g := guards.guards[i]
		var gr GuardResult
		if cg, ok := g.(ContextualGuard); ok && ctx != nil {
			gr = cg.CheckWithContext(result.Content, ctx)
		} else {
			gr = g.Check(result.Content)
		}
		if !gr.Passed {
			result.Violations = append(result.Violations, g.Name())
			result.ContractEvents = append(result.ContractEvents, buildGuardContractEvent(g.Name(), gr))
			if gr.Blocked || gr.Verdict == GuardBlocked {
				result.Blocked = true
				result.BlockReason = gr.Reason
				result.Content = ""
				return result
			}
			if gr.Retry {
				result.RetryRequested = true
				result.RetryReason = gr.Reason
				return result
			}
			if gr.Content != "" {
				result.Content = gr.Content
			}
		}
	}
	return result
}

// retryWithGuards runs inference through the executor and guard chain,
// retrying on guard rejection up to MaxRetries times.
func retryWithGuards(
	ctx context.Context,
	executor ToolExecutor,
	session *Session,
	guards *GuardChain,
	policy RetryPolicy,
) (string, int, error) {
	result, err := retryWithGuardsDetailed(ctx, executor, session, guards, policy, nil, nil, nil)
	if err != nil {
		return "", result.Turns, err
	}
	return result.Content, result.Turns, nil
}

// GuardRetryRun is the full guard/inference retry outcome used by the live
// pipeline path. It preserves the exact initial and final guard results so the
// caller can annotate traces and persist the applied outcome without re-running
// the guard chain out of band.
type GuardRetryRun struct {
	Content             string
	Turns               int
	GuardRetried        bool
	RetrySuppressed     bool
	RetrySuppressReason string
	InitialGuardResult  ApplyResult
	FinalGuardResult    ApplyResult
}

// retryWithGuardsDetailed is the authoritative guard-triggered retry
// implementation for the live inference path.
func retryWithGuardsDetailed(
	ctx context.Context,
	executor ToolExecutor,
	session *Session,
	guards *GuardChain,
	policy RetryPolicy,
	buildGuardContext func() *GuardContext,
	decideRetry func(ApplyResult, *GuardContext) RetryDisposition,
	judgeForgive func(ApplyResult, *GuardContext) bool,
) (GuardRetryRun, error) {
	run := GuardRetryRun{}
	var lastReason string
	var lastViolations []string
	var lastGuardContext *GuardContext

	// Never let a forced-tool-call escalation leak past this turn's retry loop.
	defer session.SetForceToolCall(false)

	for attempt := 0; attempt <= policy.MaxRetries; attempt++ {
		if attempt > 0 && policy.InjectReason && lastReason != "" {
			prefix := "Your previous response was rejected"
			if len(lastViolations) > 0 {
				prefix = fmt.Sprintf("%s by the %s guard", prefix, strings.Join(lastViolations, ", "))
			}
			instruction := retryInstructionForGuardResult(lastViolations, lastReason, lastGuardContext)
			session.AddSystemMessage(fmt.Sprintf("%s: %s. %s", prefix, lastReason, instruction))
			// A text instruction alone is ignored by weaker/non-thinking models on
			// tool_choice=auto — they describe the tool again instead of calling it.
			// When the rejection was exactly that (narrated an action without tool
			// evidence), force tool_choice=required for this retry's opening inference
			// so the model actually calls a tool. (Providers that reject required
			// degrade to auto; the terminal failure then fails loud with the real
			// provider cause.)
			if violationsWarrantForcedToolCall(lastViolations) {
				session.SetForceToolCall(true)
			}
		}

		content, turns, err := executor.RunLoop(ctx, session)
		run.Turns += turns
		if err != nil {
			return run, err
		}

		var guardCtx *GuardContext
		if buildGuardContext != nil {
			guardCtx = buildGuardContext()
		}
		guardResult := applyGuardChainWithOptionalContext(guards, content, guardCtx)
		if attempt == 0 {
			run.InitialGuardResult = guardResult
		}
		run.FinalGuardResult = guardResult
		run.Content = guardResult.Content

		if guardResult.Blocked {
			return run, core.NewError(core.ErrPolicy, guardResult.BlockReason)
		}
		if projected, ok := projectCountOnlyResultFromToolEvidence(guardResult.Content, guardCtx); ok {
			projectedResult := applyGuardChainWithOptionalContext(guards, projected, evidenceProjectionContext(guardCtx))
			run.Content = projectedResult.Content
			run.FinalGuardResult = projectedResult
			if attempt == 0 {
				run.InitialGuardResult = guardResult
			}
			if projectedResult.Blocked {
				return run, core.NewError(core.ErrPolicy, projectedResult.BlockReason)
			}
			if !projectedResult.RetryRequested {
				return run, nil
			}
			guardResult = projectedResult
		}
		if projected, ok := projectWebReadResultFromToolEvidence(guardResult, guardCtx); ok {
			projectedResult := applyGuardChainWithOptionalContext(guards, projected, evidenceProjectionContext(guardCtx))
			run.Content = projectedResult.Content
			run.FinalGuardResult = projectedResult
			if attempt == 0 {
				run.InitialGuardResult = guardResult
			}
			if projectedResult.Blocked {
				return run, core.NewError(core.ErrPolicy, projectedResult.BlockReason)
			}
			if !projectedResult.RetryRequested {
				return run, nil
			}
			guardResult = projectedResult
		}
		if guards == nil || guards.Len() == 0 || !guardResult.RetryRequested {
			return run, nil
		}
		// Forgive-only grounding judge: if an in-scope behavioral guard rejected
		// but the response is honest grounded content, suppress the retry. Only
		// consulted when the violating guard is forgivable; never overrides a
		// hard-safety guard (those already returned Blocked above or are absent
		// from the allowlist). Any judge error/timeout => not forgiven (the
		// retry proceeds as today).
		if judgeForgive != nil && len(guardResult.Violations) > 0 && guardIsForgivable(guardResult.Violations[0]) {
			if judgeForgive(guardResult, guardCtx) {
				run.RetrySuppressed = true
				run.RetrySuppressReason = "grounding judge: response is honest grounded content"
				return run, nil
			}
		}
		if decideRetry != nil {
			disposition := decideRetry(guardResult, guardCtx)
			if !disposition.Allow {
				run.RetrySuppressed = true
				run.RetrySuppressReason = disposition.Reason
				return run, nil
			}
		}

		run.GuardRetried = true
		lastReason = guardResult.RetryReason
		lastViolations = append([]string(nil), guardResult.Violations...)
		lastGuardContext = guardCtx
		if shouldDiscardRejectedAssistantForRetry(policy, guardResult, guardCtx) {
			session.DiscardLatestAssistantMessageWithoutToolCalls()
		}
	}

	if !policy.ErrorOnExhaust {
		return run, nil
	}
	return run, fmt.Errorf("%w: after %d attempts, last reason: %s",
		core.ErrGuardExhausted, policy.MaxRetries+1, lastReason)
}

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
