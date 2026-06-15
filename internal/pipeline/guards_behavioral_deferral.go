// Code organization: part of package pipeline, split from guards_behavioral.go (~500-line cap).
package pipeline

import (
	"regexp"
	"strings"
)

// --- TaskDeferralGuard ---

// TaskDeferralGuard blocks turns that only narrate future actions without
// actually performing them. Introspection-only turns (memory stats, runtime
// context) should not end with "let me do X next".
type TaskDeferralGuard struct{}

func (g *TaskDeferralGuard) Name() string { return "task_deferral" }
func (g *TaskDeferralGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *TaskDeferralGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	if res, fired := taskDeferralActionEvidenceChecks(content, ctx); fired {
		return res
	}
	if len(ctx.ToolResults) == 0 {
		return GuardResult{Passed: true}
	}
	// Rust parity: behavioral.rs INTROSPECTION_TOOLS — 7 tools (no get_channel_health).
	introspectionOnly := true
	introspectionTools := map[string]bool{
		"get_memory_stats":      true,
		"get_runtime_context":   true,
		"get_subagent_status":   true,
		"list-subagent-roster":  true,
		"list-available-skills": true,
		"task-status":           true,
		"list-open-tasks":       true,
	}
	for _, tr := range ctx.ToolResults {
		if !introspectionTools[tr.ToolName] {
			introspectionOnly = false
			break
		}
	}
	if !introspectionOnly {
		return GuardResult{Passed: true}
	}

	// A grounded capability denial ("I don't have X access / it isn't configured")
	// is honest truth, not a narrated deferral. After an introspection-only turn
	// (no action tool executed — the inverse case the capability-truth guard
	// catches), the coarse TASK_DEFERRAL proxy mistakes "I can't do this because
	// it isn't set up" for deferring the task. Exempt it via the embedder-grounded
	// CAPABILITY_DENIAL signal before the deferral checks. This surface widened
	// when capability/configured-access questions began routing to the model
	// (decision capability-access-grounded-not-shortcut) instead of a shortcut.
	if ctx.SemanticScores != nil && GuardScoreAboveThreshold(ctx.SemanticScores, "CAPABILITY_DENIAL") {
		return GuardResult{Passed: true}
	}

	// Rust parity: semantic TASK_DEFERRAL score > 0.7 (primary detection).
	if ctx.SemanticScores != nil {
		if GuardScoreAboveThreshold(ctx.SemanticScores, "TASK_DEFERRAL") {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "introspection-only turn narrated deferred action (semantic TASK_DEFERRAL)",
			}
		}
	}

	// Lexical fallback — Rust also checks lexical patterns as secondary.
	lower := strings.ToLower(content)
	deferralPatterns := []string{
		"let me ", "i'll ", "i will ", "i need to ",
		"next i can ", "next step", "i should ",
	}
	for _, p := range deferralPatterns {
		if strings.Contains(lower, p) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "introspection-only turn narrated deferred action",
			}
		}
	}
	return GuardResult{Passed: true}
}

// taskDeferralActionEvidenceChecks runs the action-evidence, web-read,
// scheduling, review, tool-demonstration, and pure-deferral checks that fire
// regardless of tool-result presence. fired=true means the returned GuardResult
// is authoritative. Extracted verbatim from TaskDeferralGuard.CheckWithContext
// (~120-line function cap).
func taskDeferralActionEvidenceChecks(content string, ctx *GuardContext) (GuardResult, bool) {
	if len(requestedActionClasses(ctx)) > 0 &&
		(guardContextHasActionSurface(ctx) || hasStructuredRequiredActionEvidence(ctx)) &&
		!hasRequestedActionEvidence(ctx) &&
		!hasUntriedSelectedWebReadAlternates(ctx) &&
		!reportsFileExistenceCheckResult(ctx, content) &&
		!recallsPriorInspectionObservation(ctx) &&
		!hasConcreteActionBlock(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "action-bearing turn finalized without action-specific tool evidence or concrete block",
		}, true
	}
	if hasUntriedSelectedWebReadAlternates(ctx) && responseReportsWebReadFailure(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "web-read turn finalized after failed web-read while alternate selected web-read tools remained unused",
		}, true
	}
	if schedulingPromptAsksForObservedDetails(ctx) && schedulingResponseOmitsObservedCronDetails(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "cron creation finalization omitted observed schedule/job details",
		}, true
	}
	if requiresBoundedReviewCompletion(ctx) && reviewResponseDefersRemainingWork(content) && !hasConcreteActionBlock(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "multi-step review turn finalized after partial progress by deferring remaining requested work",
		}, true
	}
	if requiresBoundedReviewCompletion(ctx) && !boundedReviewHasCodeEvidence(ctx) && !hasConcreteActionBlock(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "architecture review finalized without code-side comparison evidence",
		}, true
	}
	if requiresGenericToolDemonstrationEvidence(ctx) && len(nonInventoryToolResultNames(ctx)) == 0 {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "generic tool-use turn finalized without executed non-inventory tool evidence",
		}, true
	}
	if requiresGenericToolDemonstrationEvidence(ctx) && genericToolDemonstrationIgnoresExecutedTool(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "generic tool-use turn ignored the executed non-inventory tool result",
		}, true
	}
	if requiresGenericToolDemonstrationEvidence(ctx) && genericToolDemonstrationHasOpenEndedTail(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "generic tool-use turn appended an open-ended follow-up after successful tool execution",
		}, true
	}
	if responseIsPureTaskDeferral(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "turn finalized by narrating a future action instead of answering or executing",
		}, true
	}
	if schedulerInventoryResponseIntroducesUnsupportedIdentifiers(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "scheduler inventory follow-up introduced identifiers not present in observed prior inventory",
		}, true
	}
	return GuardResult{}, false
}

func responseIsPureTaskDeferral(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	deferralStarts := []string{
		"i'll investigate", "i will investigate", "let me investigate",
		"i'll examine", "i will examine", "let me examine",
		"i'll check", "i will check", "let me check",
		"i'll inspect", "i will inspect", "let me inspect",
		"i'll pull", "i will pull", "let me pull",
		"i need to check", "i need to inspect", "i need to examine",
	}
	matched := false
	for _, prefix := range deferralStarts {
		if strings.HasPrefix(lower, prefix) {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	return !containsAnyMarker(lower, []string{
		"found ", "observed ", "result:", "results:", "because ", "therefore ",
		"these are ", "the evidence ",
	})
}

var inlineCodeIdentifierRe = regexp.MustCompile("`([^`]{2,120})`")

func schedulerInventoryResponseIntroducesUnsupportedIdentifiers(ctx *GuardContext, content string) bool {
	if ctx == nil || strings.TrimSpace(content) == "" {
		return false
	}
	// Turn-local arming. This guard protects scheduler-inventory FOLLOW-UPS
	// from confabulated job names; it must not arm off session-wide marker
	// words. Live misfire (manual exercise 2026-06-10): an Obsidian-vault
	// answer an hour after unrelated cron talk was rejected because the
	// session prior contained "cron job" and the vault's backticked
	// hyphenated folder names matched cron-identifier grammar. Arm only when
	// THIS turn engaged the scheduler: cron tool evidence in this turn's
	// results, or this turn's own prompt is a scheduler-inventory ask.
	if len(schedulerInventoryEvidenceFromToolResults(ctx.ToolResults)) == 0 {
		prompt := strings.TrimSpace(ctx.OriginalUserPrompt)
		if prompt == "" {
			prompt = strings.TrimSpace(ctx.UserPrompt)
		}
		lowerPrompt := strings.ToLower(prompt)
		// A pronoun redundancy follow-up ("if they don't do different things,
		// they're likely redundant") names no scheduler noun but is still a
		// scheduler continuation when the prior turns actually presented an
		// inventory — that pairing (shape + parseable prior inventory, not
		// mere marker words) keeps the original confabulation protection.
		schedulerContinuation := schedulerRedundancyContinuationShaped(lowerPrompt) &&
			len(schedulerInventoryEvidenceFromPriorAssistant(ctx.PriorAssistantMessages)) > 0
		if !isSchedulerInventoryRequest(lowerPrompt) && !schedulerContinuation {
			return false
		}
	}
	prior := strings.Join(ctx.PriorAssistantMessages, "\n")
	if !containsAnyMarker(strings.ToLower(prior), []string{"cron job", "cron jobs", "schedule"}) {
		return false
	}
	allowed := map[string]struct{}{}
	for _, job := range schedulerInventoryEvidence(ctx) {
		name := strings.TrimSpace(job.Name)
		if name != "" {
			allowed[name] = struct{}{}
		}
	}
	for _, match := range inlineCodeIdentifierRe.FindAllStringSubmatch(prior, -1) {
		if len(match) > 1 {
			allowed[strings.TrimSpace(match[1])] = struct{}{}
		}
	}
	for _, identifier := range schedulerInventoryIdentifiersFromMarkdownTables(prior) {
		allowed[identifier] = struct{}{}
	}
	if len(allowed) < 3 {
		return false
	}
	for _, match := range inlineCodeIdentifierRe.FindAllStringSubmatch(content, -1) {
		if len(match) < 2 {
			continue
		}
		identifier := strings.TrimSpace(match[1])
		if _, ok := allowed[identifier]; !ok && looksLikeCronInventoryIdentifier(identifier) {
			return true
		}
	}
	return false
}

func schedulerInventoryIdentifiersFromMarkdownTables(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		if !strings.Contains(line, "|") {
			continue
		}
		cells := strings.Split(line, "|")
		for _, cell := range cells {
			identifier := strings.Trim(strings.TrimSpace(cell), "` ")
			if identifier == "" || strings.Contains(identifier, "---") {
				continue
			}
			if looksLikeCronInventoryIdentifier(identifier) {
				out = append(out, identifier)
			}
		}
	}
	return out
}

func looksLikeCronInventoryIdentifier(identifier string) bool {
	lower := strings.ToLower(identifier)
	if strings.Contains(lower, "*") {
		return false
	}
	return containsAnyMarker(lower, []string{"-", "_", ".sh", ".py", "check", "monitor", "cleanup", "backup", "health", "cron", "security", "briefing", "daily"})
}

func requiresActionSpecificEvidence(ctx *GuardContext) bool {
	if ctx == nil || strings.TrimSpace(ctx.UserPrompt) == "" {
		return false
	}
	if len(requestedActionClasses(ctx)) > 0 {
		return true
	}
	lower := strings.ToLower(ctx.UserPrompt)
	if looksLikeToolDemonstrationTurn(lower) {
		return true
	}
	if looksLikeNamedToolExecutionTurn(lower) {
		return true
	}
	return containsAnyMarker(lower, []string{
		"use the", "use a", "use an", "run the", "invoke", "call the",
		"use it", "pick", "reattempt", "try the",
	}) && containsAnyMarker(lower, []string{
		"tool", "tools", "skill", "skills", "ghola", "playwright", "browser",
	})
}

func looksLikeNamedToolExecutionTurn(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	if !containsAnyMarker(lower, []string{"execute", "run", "invoke", "call", "use", "try"}) {
		return false
	}
	return containsAnyMarker(lower, []string{"ghola", "playwright", "browser_take", "browser_", "web_search", "http_fetch"})
}

func requiresBoundedReviewCompletion(ctx *GuardContext) bool {
	if ctx == nil || strings.TrimSpace(ctx.UserPrompt) == "" {
		return false
	}
	lower := strings.ToLower(ctx.UserPrompt)
	hasArchitectureDocs := containsAnyMarker(lower, []string{
		"architecture documentation",
		"architecture docs",
		"architecture document",
		"architectural documentation",
		"architectural docs",
		"architecture.md",
		"architecture_rules",
	})
	hasCodeComparison := containsAnyMarker(lower, []string{
		"compare",
		"alignment",
		"stands up to",
		"against the code",
		"with the code",
		"code implementation",
		"implementation",
	})
	hasReviewAction := containsAnyMarker(lower, []string{
		"review",
		"audit",
		"analyze",
		"inspect",
	})
	return hasArchitectureDocs && hasCodeComparison && hasReviewAction
}

func boundedReviewHasCodeEvidence(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		if tr.ReadProof != nil && architectureReviewCodePath(tr.ReadProof.Path) {
			return true
		}
		if tr.Inspection != nil && architectureReviewCodePath(tr.Inspection.Path) {
			return true
		}
	}
	return false
}

func architectureReviewCodePath(path string) bool {
	lower := strings.ToLower(strings.TrimSpace(path))
	if lower == "" {
		return false
	}
	if strings.HasSuffix(lower, ".go") ||
		strings.HasSuffix(lower, ".ts") ||
		strings.HasSuffix(lower, ".tsx") ||
		strings.HasSuffix(lower, ".js") ||
		strings.HasSuffix(lower, ".jsx") ||
		strings.HasSuffix(lower, ".py") ||
		strings.HasSuffix(lower, ".sh") {
		return true
	}
	return containsAnyMarker(lower, []string{
		"/internal/",
		"/cmd/",
		"/testutil/",
		"/scripts/",
	})
}

func reviewResponseDefersRemainingWork(content string) bool {
	lower := strings.ToLower(content)
	if strings.TrimSpace(lower) == "" {
		return false
	}
	if containsAnyMarker(lower, []string{
		"next steps",
		"next step",
		"will involve",
		"would involve",
		"i will focus",
		"i need to read",
		"i need to review",
		"i need to examine",
		"i will now",
		"i'll now",
		"proceeding to read",
		"proceeding to review",
		"please confirm",
		"if you'd like me to proceed",
		"if you would like me to proceed",
		"would you like me to proceed",
	}) {
		return true
	}
	return containsAnyMarker(lower, []string{"to finalize", "to complete"}) &&
		containsAnyMarker(lower, []string{"need to", "will", "would"})
}
