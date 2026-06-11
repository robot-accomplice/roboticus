package pipeline

import (
	"regexp"
	"strings"

	agenttools "roboticus/internal/agent/tools"
)

// --- CodeAuditEvidenceOrderGuard ---

// CodeAuditEvidenceOrderGuard retries code-audit advice that starts from
// repository/tooling metadata instead of implementation evidence.
type CodeAuditEvidenceOrderGuard struct{}

func (g *CodeAuditEvidenceOrderGuard) Name() string { return "code_audit_evidence_order" }
func (g *CodeAuditEvidenceOrderGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *CodeAuditEvidenceOrderGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	prompt := strings.ToLower(ctx.UserPrompt)
	if !containsAnyMarker(prompt, []string{"code audit", "audit the code", "review the code", "implementation audit"}) {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)
	if !startsWithSecondaryAuditTarget(lower) {
		return GuardResult{Passed: true}
	}
	if containsAnyMarker(lower, []string{"internal", "cmd", "docs", "scripts", "testutil", "source", "tests", "configuration"}) {
		return GuardResult{Passed: true}
	}
	return GuardResult{
		Passed: false,
		Retry:  true,
		Reason: "code audit advice prioritized secondary repository/tooling/generated state over source, documentation, tests, or configuration",
	}
}

func startsWithSecondaryAuditTarget(lower string) bool {
	secondaryTargets := []string{
		"inspect the `.git", "inspect `.git", "start with `.git", "begin with `.git",
		"inspect the .git", "inspect .git", "start with .git", "begin with .git",
		"would inspect the `.git", "would inspect `.git", "would inspect the .git", "would inspect .git",
		"i'd inspect the `.git", "i would inspect the `.git", "i'd inspect .git", "i would inspect .git",
		"version control history", "version-control history",
		"inspect the `.github", "inspect `.github", "would inspect `.github", "i would inspect `.github",
		"inspect the `.cursor", "inspect `.cursor", "would inspect `.cursor", "i would inspect `.cursor",
		"inspect the `.serena", "inspect `.serena", "would inspect `.serena", "i would inspect `.serena",
		"inspect the `.claude", "inspect `.claude", "would inspect `.claude", "i would inspect `.claude",
		"inspect the `.playwright", "inspect `.playwright", "would inspect `.playwright", "i would inspect `.playwright",
		"inspect the `.pla", "inspect `.pla", "would inspect `.pla", "i would inspect `.pla",
		"inspect the `.play", "inspect `.play", "would inspect `.play", "i would inspect `.play",
		"inspect hidden", "would inspect hidden", "hidden directory", "hidden tool",
		"inspect generated", "would inspect generated", "generated artifacts",
		"inspect cache", "would inspect cache", "inspect tmp", "would inspect tmp",
	}
	return containsAnyMarker(lower, secondaryTargets)
}

// --- NamedTopicContinuityGuard ---

// NamedTopicContinuityGuard retries return-to-topic answers that omit an
// explicit topic name the operator already assigned in the current session.
type NamedTopicContinuityGuard struct{}

func (g *NamedTopicContinuityGuard) Name() string { return "named_topic_continuity" }
func (g *NamedTopicContinuityGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *NamedTopicContinuityGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || len(ctx.NamedTopicAnchors) == 0 {
		return GuardResult{Passed: true}
	}
	if exactOutputContractPrompt(ctx.UserPrompt) {
		return GuardResult{Passed: true}
	}
	if !returnToPriorTopicPrompt(ctx.UserPrompt) {
		return GuardResult{Passed: true}
	}
	lower := normalizeAnchorTypography(strings.ToLower(content))
	for _, anchor := range ctx.NamedTopicAnchors {
		if strings.Contains(lower, normalizeAnchorTypography(strings.ToLower(anchor))) {
			return GuardResult{Passed: true}
		}
	}
	return GuardResult{
		Passed: false,
		Retry:  true,
		Reason: "return-to-topic answer omitted explicit named current-session topic anchor",
	}
}

// normalizeAnchorTypography folds typographic dash and space variants to their
// ASCII forms so anchor matching is about the NAME, not the byte rendering.
// Live run-6 fact: the model wrote the operator's anchor
// "continuity-under-interruption" with U+2011 non-breaking hyphens; byte-literal
// Contains missed it and a correct answer was rejected into retry exhaustion.
func normalizeAnchorTypography(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '‐', '‑', '‒', '–', '—', '―', '−':
			return '-'
		case ' ', ' ', ' ':
			return ' '
		}
		return r
	}, s)
}

var namedTopicAnchorRe = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]+(?:-[A-Za-z0-9]+)+\b`)

func namedTopicAnchorsFromMessage(content string) []string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || !explicitNamedTopicContext(trimmed) {
		return nil
	}
	matches := namedTopicAnchorRe.FindAllString(trimmed, -1)
	anchors := make([]string, 0, len(matches))
	for _, match := range matches {
		anchor := strings.ToLower(strings.Trim(match, "`\"'.,;:()[]{}"))
		if len(anchor) < 8 || strings.Count(anchor, "-") == 0 {
			continue
		}
		anchors = append(anchors, anchor)
	}
	return anchors
}

func explicitNamedTopicContext(content string) bool {
	lower := strings.ToLower(content)
	return containsAnyMarker(lower, []string{
		"narrowed concern",
		"call that",
		"call this",
		"named concern",
		"name for",
		"named topic",
	})
}

func returnToPriorTopicPrompt(prompt string) bool {
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
		"return to",
		"back to",
		"narrowed topic",
		"what did we narrow",
		"restate the narrowed",
		"resume",
	})
}

func exactOutputContractPrompt(prompt string) bool {
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
		"answer with only",
		"reply with only",
		"respond with only",
		"answer only",
		"reply only",
		"respond only",
	})
}

func dedupeStringsPreserveOrder(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}

// --- SubagentClaimGuard ---

// SubagentClaimGuard detects responses that narrate delegation instead of
// responding directly. If the model says "let me delegate" but no subagent
// task actually completed, the response is rejected for retry.
type SubagentClaimGuard struct{}

func (g *SubagentClaimGuard) Name() string { return "subagent_claim" }
func (g *SubagentClaimGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *SubagentClaimGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	prov := ctx.DelegationProvenance
	if prov.SubagentTaskStarted && prov.SubagentTaskCompleted && prov.SubagentResultAttached {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)

	markers := []string{
		"let me delegate", "delegating to", "i have a specialist",
		"passing this to", "routing to my", "subagent-generated",
		"my specialist will", "handing off to",
		"i'll delegate", "i will delegate", "delegate the task",
		"delegate this to", "let me hand this off",
		"came directly from the running subagent",
		"standing by for tasking",
	}

	// Short-turn exemption: if content is under 100 chars and contains
	// no delegation markers or subagent names, skip (Rust parity).
	if len(content) < 100 {
		hasMarker := false
		for _, m := range markers {
			if strings.Contains(lower, m) {
				hasMarker = true
				break
			}
		}
		if !hasMarker {
			hasSubagentName := false
			for _, name := range ctx.SubagentNames {
				if strings.Contains(lower, strings.ToLower(name)) {
					hasSubagentName = true
					break
				}
			}
			if !hasSubagentName {
				return GuardResult{Passed: true}
			}
		}
	}

	for _, m := range markers {
		if strings.Contains(lower, m) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "narrated delegation without completing subagent lifecycle",
			}
		}
	}
	return GuardResult{Passed: true}
}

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
		}
	}
	if hasUntriedSelectedWebReadAlternates(ctx) && responseReportsWebReadFailure(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "web-read turn finalized after failed web-read while alternate selected web-read tools remained unused",
		}
	}
	if schedulingPromptAsksForObservedDetails(ctx) && schedulingResponseOmitsObservedCronDetails(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "cron creation finalization omitted observed schedule/job details",
		}
	}
	if requiresBoundedReviewCompletion(ctx) && reviewResponseDefersRemainingWork(content) && !hasConcreteActionBlock(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "multi-step review turn finalized after partial progress by deferring remaining requested work",
		}
	}
	if requiresBoundedReviewCompletion(ctx) && !boundedReviewHasCodeEvidence(ctx) && !hasConcreteActionBlock(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "architecture review finalized without code-side comparison evidence",
		}
	}
	if requiresGenericToolDemonstrationEvidence(ctx) && len(nonInventoryToolResultNames(ctx)) == 0 {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "generic tool-use turn finalized without executed non-inventory tool evidence",
		}
	}
	if requiresGenericToolDemonstrationEvidence(ctx) && genericToolDemonstrationIgnoresExecutedTool(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "generic tool-use turn ignored the executed non-inventory tool result",
		}
	}
	if requiresGenericToolDemonstrationEvidence(ctx) && genericToolDemonstrationHasOpenEndedTail(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "generic tool-use turn appended an open-ended follow-up after successful tool execution",
		}
	}
	if responseIsPureTaskDeferral(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "turn finalized by narrating a future action instead of answering or executing",
		}
	}
	if schedulerInventoryResponseIntroducesUnsupportedIdentifiers(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "scheduler inventory follow-up introduced identifiers not present in observed prior inventory",
		}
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

func requiresGenericToolDemonstrationEvidence(ctx *GuardContext) bool {
	return ctx != nil &&
		guardContextHasActionSurface(ctx) &&
		requiresActionSpecificEvidence(ctx) &&
		requestedActionClass(ctx) == agenttools.OperationUnknown
}

func hasStructuredRequiredActionEvidence(ctx *GuardContext) bool {
	return ctx != nil && len(ctx.RequiredActionEvidence) > 0
}

func hasEnforceableRequiredActionEvidence(ctx *GuardContext) bool {
	if ctx == nil || len(ctx.RequiredActionEvidence) == 0 {
		return false
	}
	for _, class := range requestedActionClasses(ctx) {
		for _, name := range ctx.SelectedToolNames {
			if toolResultMatchesRequestedAction(class, name) {
				return true
			}
		}
		for _, result := range ctx.ToolResults {
			if toolResultMatchesRequestedAction(class, result.ToolName) {
				return true
			}
		}
	}
	return false
}

func guardContextHasActionSurface(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	return len(ctx.SelectedToolNames) > 0 || len(ctx.ToolResults) > 0
}

func requestedActionClass(ctx *GuardContext) agenttools.OperationClass {
	classes := requestedActionClasses(ctx)
	if len(classes) > 0 {
		return classes[0]
	}
	return agenttools.OperationUnknown
}

func requestedActionClasses(ctx *GuardContext) []agenttools.OperationClass {
	if ctx == nil {
		return nil
	}
	var classes []agenttools.OperationClass
	seen := map[agenttools.OperationClass]struct{}{}
	for _, item := range ctx.RequiredActionEvidence {
		class := agenttools.OperationClass(strings.TrimSpace(item))
		if class == "" || class == agenttools.OperationUnknown {
			continue
		}
		if _, ok := seen[class]; ok {
			continue
		}
		seen[class] = struct{}{}
		classes = append(classes, class)
	}
	if len(classes) > 0 {
		return classes
	}
	lower := strings.ToLower(ctx.UserPrompt)
	switch {
	case looksLikeSchedulingTask(lower):
		return []agenttools.OperationClass{agenttools.OperationScheduling}
	case looksLikeArtifactWriteTurn(ctx.UserPrompt):
		return []agenttools.OperationClass{agenttools.OperationArtifactWrite}
	case looksLikePublicWebReadTurn(ctx.UserPrompt):
		return []agenttools.OperationClass{agenttools.OperationWebRead}
	case looksLikeFocusedInspectionTurn(ctx.UserPrompt) && inspectionPromptHasResolvableTarget(ctx.UserPrompt):
		return []agenttools.OperationClass{agenttools.OperationWorkspaceInspect}
	default:
		return nil
	}
}

func looksLikeArtifactWriteTurn(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	return len(ParseExpectedArtifactSpecs(content)) > 0 ||
		looksLikeArtifactWriteRetryTurn(content) ||
		looksLikeBoundedAuthoringTask(lower) ||
		looksLikeFilesystemAuthoringTurn(lower)
}

func genericToolDemonstrationIgnoresExecutedTool(ctx *GuardContext, content string) bool {
	executed := nonInventorySuccessfulToolNames(ctx)
	if len(executed) == 0 {
		return false
	}
	lower := strings.ToLower(content)
	for _, name := range executed {
		if contentMentionsExecutedTool(lower, name) {
			return false
		}
	}
	return true
}

func genericToolDemonstrationHasOpenEndedTail(ctx *GuardContext, content string) bool {
	if len(nonInventoryToolResultNames(ctx)) == 0 {
		return false
	}
	lower := strings.ToLower(content)
	return containsAnyMarker(lower, []string{
		"i will ",
		"i'll ",
		"if you need",
		"if you confirm",
		"let me know",
		"please confirm",
		"to proceed",
		"to finalize",
		"must now",
		"would you like",
		"what else",
		"anything else",
		"need further",
		"need specific actions",
		"another inquiry",
	})
}

func nonInventorySuccessfulToolNames(ctx *GuardContext) []string {
	if ctx == nil {
		return nil
	}
	out := make([]string, 0, len(ctx.ToolResults))
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		op := agenttools.OperationClassForName(tr.ToolName)
		if isGenericIntrospectionOperation(op) {
			continue
		}
		out = append(out, strings.TrimSpace(tr.ToolName))
	}
	return out
}

func nonInventoryToolResultNames(ctx *GuardContext) []string {
	if ctx == nil {
		return nil
	}
	out := make([]string, 0, len(ctx.ToolResults))
	for _, tr := range ctx.ToolResults {
		op := agenttools.OperationClassForName(tr.ToolName)
		if isGenericIntrospectionOperation(op) {
			continue
		}
		out = append(out, strings.TrimSpace(tr.ToolName))
	}
	return out
}

func contentMentionsExecutedTool(lowerContent, toolName string) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return false
	}
	if strings.Contains(lowerContent, name) ||
		strings.Contains(lowerContent, strings.ReplaceAll(name, "_", " ")) ||
		strings.Contains(lowerContent, strings.ReplaceAll(name, "-", " ")) {
		return true
	}
	switch name {
	case "inventory_projects":
		return containsAnyMarker(lowerContent, []string{"project inventory", "inventoried", "workspace project", "projects in"})
	case "list_directory":
		return containsAnyMarker(lowerContent, []string{"listed", "directory", "folder contains", "files in"})
	case "glob_files":
		return containsAnyMarker(lowerContent, []string{"matched files", "glob", "files matching", "found files"})
	case "read_file":
		return containsAnyMarker(lowerContent, []string{"read_file", "read file", "file content"})
	case "ghola", "http_fetch", "web_search":
		return containsAnyMarker(lowerContent, []string{"fetched", "searched", "web", "page"})
	default:
		return false
	}
}

func hasRequestedActionEvidence(ctx *GuardContext) bool {
	requested := requestedActionClasses(ctx)
	if len(requested) == 0 {
		return false
	}
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		for _, class := range requested {
			if toolResultMatchesRequestedAction(class, tr.ToolName) {
				return true
			}
		}
	}
	return false
}

func hasUntriedSelectedWebReadAlternates(ctx *GuardContext) bool {
	if ctx == nil || requestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	selected := selectedWebReadToolSet(ctx.SelectedToolNames)
	if len(selected) < 2 {
		return false
	}
	attempted := map[string]struct{}{}
	for _, tr := range ctx.ToolResults {
		name := strings.ToLower(strings.TrimSpace(tr.ToolName))
		if _, ok := selected[name]; ok {
			attempted[name] = struct{}{}
		}
	}
	if len(attempted) == 0 || len(attempted) >= len(selected) {
		return false
	}
	return !hasSuccessfulSelectedWebReadResult(ctx, selected)
}

func hasSuccessfulSelectedWebReadResult(ctx *GuardContext, selected map[string]struct{}) bool {
	for _, tr := range ctx.ToolResults {
		name := strings.ToLower(strings.TrimSpace(tr.ToolName))
		if _, ok := selected[name]; !ok {
			continue
		}
		if !toolResultSignalsFailure(tr) {
			return true
		}
	}
	return false
}

func selectedWebReadToolSet(names []string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" || agenttools.OperationClassForName(name) != agenttools.OperationWebRead {
			continue
		}
		out[name] = struct{}{}
	}
	return out
}

func responseReportsWebReadFailure(content string) bool {
	lower := strings.ToLower(content)
	return containsAnyMarker(lower, []string{
		"captcha",
		"search failed",
		"search tool failed",
		"web search failed",
		"web search tool failed",
		"web search is unavailable",
		"couldn't pull",
		"could not pull",
		"couldn't retrieve",
		"could not retrieve",
		"couldn't fetch",
		"could not fetch",
		"without successful public web evidence",
		"without successful web evidence",
	})
}

func reportsFileExistenceCheckResult(ctx *GuardContext, content string) bool {
	if ctx == nil {
		return false
	}
	promptLower := strings.ToLower(ctx.UserPrompt)
	if !strings.Contains(promptLower, "check whether") || !strings.Contains(promptLower, "exists") {
		return false
	}
	contentLower := strings.ToLower(content)
	if !strings.Contains(contentLower, "exists") {
		return false
	}
	for _, path := range extractInspectionPathCandidates(ctx.UserPrompt) {
		trimmed := strings.TrimSpace(path)
		if trimmed != "" && strings.Contains(content, trimmed) {
			return true
		}
	}
	for _, token := range strings.Fields(ctx.UserPrompt) {
		candidate := strings.Trim(token, "`'\".,;:()[]{}")
		if strings.Contains(candidate, "/") && strings.Contains(content, candidate) {
			return true
		}
	}
	return false
}

func schedulingPromptAsksForObservedDetails(ctx *GuardContext) bool {
	if ctx == nil || requestedActionClass(ctx) != agenttools.OperationScheduling {
		return false
	}
	lower := strings.ToLower(ctx.UserPrompt)
	return containsAnyMarker(lower, []string{
		"what was scheduled",
		"exactly what",
		"tell me what",
		"show what",
		"confirm what",
	})
}

func schedulingResponseOmitsObservedCronDetails(ctx *GuardContext, content string) bool {
	if ctx == nil {
		return false
	}
	contentLower := strings.ToLower(content)
	for _, tr := range ctx.ToolResults {
		if !strings.EqualFold(strings.TrimSpace(tr.ToolName), "cron") || toolResultSignalsFailure(tr) {
			continue
		}
		outputLower := strings.ToLower(tr.Output)
		if !containsAnyMarker(outputLower, []string{"created cron job", "schedule="}) {
			continue
		}
		schedule := extractCronScheduleFromOutput(tr.Output)
		if schedule != "" && !strings.Contains(content, schedule) {
			return true
		}
		jobID := extractCronIDFromOutput(tr.Output)
		if jobID != "" && !strings.Contains(contentLower, strings.ToLower(jobID)) {
			return true
		}
	}
	return false
}

var cronScheduleMarkerRE = regexp.MustCompile(`schedule=([^,\)\s]+)`)
var cronIDMarkerRE = regexp.MustCompile(`\bid=([^,\)\s]+)`)

func extractCronScheduleFromOutput(output string) string {
	matches := cronScheduleMarkerRE.FindStringSubmatch(output)
	if len(matches) < 2 {
		return ""
	}
	return strings.TrimSpace(matches[1])
}

func extractCronIDFromOutput(output string) string {
	matches := cronIDMarkerRE.FindStringSubmatch(output)
	if len(matches) < 2 {
		return ""
	}
	return strings.TrimSpace(matches[1])
}

func toolResultMatchesRequestedAction(requested agenttools.OperationClass, toolName string) bool {
	actual := agenttools.OperationClassForName(toolName)
	if requested == agenttools.OperationUnknown {
		return !isGenericIntrospectionOperation(actual)
	}
	switch requested {
	case agenttools.OperationScheduling:
		return actual == agenttools.OperationScheduling
	case agenttools.OperationWebRead:
		return actual == agenttools.OperationWebRead ||
			(actual == agenttools.OperationExecution && selectedToolNameIsBrowserLike(toolName))
	case agenttools.OperationWorkspaceInspect:
		return actual == agenttools.OperationWorkspaceInspect ||
			actual == agenttools.OperationArtifactRead ||
			actual == agenttools.OperationInspection
	default:
		return actual == requested
	}
}

func isGenericIntrospectionOperation(op agenttools.OperationClass) bool {
	switch op {
	case agenttools.OperationRuntimeContextRead,
		agenttools.OperationCapabilityInventory,
		agenttools.OperationMemoryRead,
		agenttools.OperationTaskInspection:
		return true
	default:
		return false
	}
}

func hasConcreteActionBlock(ctx *GuardContext, content string) bool {
	lower := strings.ToLower(content)
	if !containsAnyMarker(lower, []string{
		"error", "failed", "denied", "blocked", "not allowed", "policy", "sandbox",
		"unavailable", "couldn't", "could not", "cannot", "can't",
	}) {
		return false
	}
	if reportsMissingRequiredToolSurface(ctx, lower) {
		return true
	}
	requested := requestedActionClass(ctx)
	for _, tr := range ctx.ToolResults {
		if !toolResultSignalsFailure(tr) {
			continue
		}
		if requested == agenttools.OperationUnknown || toolResultMatchesRequestedAction(requested, tr.ToolName) {
			return true
		}
	}
	return guardContextHasPolicyOrSandboxDenial(ctx)
}

func reportsMissingRequiredToolSurface(ctx *GuardContext, lower string) bool {
	if ctx == nil || hasEnforceableRequiredActionEvidence(ctx) {
		return false
	}
	for _, class := range requestedActionClasses(ctx) {
		switch class {
		case agenttools.OperationWebRead:
			if containsAnyMarker(lower, []string{
				"no web-read tool is selected",
				"no web read tool is selected",
				"no web-read tools are selected",
				"no web read tools are selected",
				"no web-read tool surface",
				"no web read tool surface",
			}) {
				return true
			}
		case agenttools.OperationArtifactWrite:
			if containsAnyMarker(lower, []string{
				"no artifact-write tool is selected",
				"no artifact write tool is selected",
				"no artifact-writing tool is selected",
				"no artifact writing tool is selected",
				"no write tool is selected",
				"no artifact-write tool surface",
			}) {
				return true
			}
		case agenttools.OperationWorkspaceInspect, agenttools.OperationInspection, agenttools.OperationArtifactRead:
			if containsAnyMarker(lower, []string{
				"no inspection tool is selected",
				"no workspace inspection tool is selected",
				"no file-read tool is selected",
				"no file read tool is selected",
				"no source-read tool is selected",
				"no source read tool is selected",
				"no inspection tool surface",
			}) {
				return true
			}
		case agenttools.OperationScheduling:
			if containsAnyMarker(lower, []string{
				"no scheduling tool is selected",
				"no cron tool is selected",
				"no scheduler tool is selected",
				"no scheduling tool surface",
			}) {
				return true
			}
		}
	}
	return false
}

// --- ClarificationDeflectionGuard ---

// ClarificationDeflectionGuard catches canned responses that ask the user to
// restate context that is already present in the current prompt. This covers
// boilerplate like "Please provide the last message or the context..." which
// creates circular conversation flow instead of directly helping.
type ClarificationDeflectionGuard struct{}

var clarificationDeflectionMarkers = []string{
	"please provide the last message",
	"please provide the context you want me to respond to",
	"please provide the last message or the context",
	"and i will generate a revised",
	"avoiding direct repetition or circular responses",
	"you need me to address the conversation flow",
}

func (g *ClarificationDeflectionGuard) Name() string { return "clarification_deflection" }
func (g *ClarificationDeflectionGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *ClarificationDeflectionGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || strings.TrimSpace(ctx.UserPrompt) == "" {
		return GuardResult{Passed: true}
	}

	lower := strings.ToLower(content)
	matchCount := 0
	for _, marker := range clarificationDeflectionMarkers {
		if strings.Contains(lower, marker) {
			matchCount++
		}
	}

	// Require multiple markers so we catch canned boilerplate, not normal
	// targeted clarification questions.
	if matchCount >= 2 {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "response deflected by asking the user to restate already-provided context",
			Verdict: GuardRetryRequested,
		}
	}

	return GuardResult{Passed: true}
}

// --- InternalJargonGuard ---

// InternalJargonGuard strips internal infrastructure details from responses:
// subagent names, tool inventories, runtime state dumps.
type InternalJargonGuard struct{}

func (g *InternalJargonGuard) Name() string { return "internal_jargon" }
func (g *InternalJargonGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *InternalJargonGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)

	// Semantic check (primary): NARRATED_DELEGATION baseline margin above its
	// configured threshold. (Was an absolute-cosine `> 0.8` check ported from
	// behavioral.rs; the classifier now scores a baseline margin, so this uses the
	// same per-category margin threshold as the other guards — see
	// GuardScoreAboveThreshold and guardExemplars.)
	if ctx.SemanticScores != nil && GuardScoreAboveThreshold(ctx.SemanticScores, "NARRATED_DELEGATION") {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "semantic NARRATED_DELEGATION margin exceeded threshold",
			Verdict: GuardRetryRequested,
		}
	}

	// Rust parity: line-level stripping for delegation jargon prefixes.
	delegationPrefixes := []string{"centralized delegation", "delegation gate"}
	{
		lines := strings.Split(content, "\n")
		var kept []string
		stripped := false
		for _, line := range lines {
			lineLower := strings.ToLower(strings.TrimSpace(line))
			drop := false
			for _, prefix := range delegationPrefixes {
				if strings.HasPrefix(lineLower, prefix) {
					drop = true
					stripped = true
					break
				}
			}
			if !drop {
				kept = append(kept, line)
			}
		}
		if stripped {
			cleaned := strings.TrimSpace(strings.Join(kept, "\n"))
			if cleaned == "" {
				return GuardResult{
					Passed:  false,
					Retry:   true,
					Reason:  "response consisted entirely of delegation jargon",
					Verdict: GuardRetryRequested,
				}
			}
			return GuardResult{
				Passed:  false,
				Content: cleaned,
				Reason:  "delegation jargon lines stripped",
				Verdict: GuardRewritten,
			}
		}
	}

	// Lexical fallback: infrastructure terminology markers.
	// These serve as a safety net when semantic scores are unavailable.
	infraMarkers := []string{
		"decomposition gate decision", "expected_utility_margin",
		"active model:", "enabled subagents:", "pipeline stage",
		"guard chain", "react loop", "inference_costs",
		"safety layers", "behavioral checks", "behavioral check",
		"the model responds", "the model's response",
		"simulate behavioral", "response reliability",
		"over-refusing", "boilerplate warnings",
	}
	for _, m := range infraMarkers {
		if strings.Contains(lower, m) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "infrastructure terminology leaked: " + m,
			}
		}
	}

	// Subagent name leak.
	for _, name := range ctx.SubagentNames {
		if strings.Contains(lower, strings.ToLower(name)) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "subagent name leaked: " + name,
			}
		}
	}

	return GuardResult{Passed: true}
}

// --- DeclaredActionGuard ---

// DeclaredActionGuard detects when a user declares a physical action
// (attack, grab, cast, dodge) but the response doesn't resolve it.
// Primarily relevant for interactive fiction and tabletop RPG contexts.
type DeclaredActionGuard struct{}

var actionVerbs = []string{
	"attack", "stab", "grab", "cast", "hide", "dodge", "climb",
	"shoot", "throw", "kick", "punch", "slash", "block", "parry",
	"charge", "flee", "sneak", "search", "pick up", "open",
}

func (g *DeclaredActionGuard) Name() string { return "declared_action" }
func (g *DeclaredActionGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *DeclaredActionGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || ctx.UserPrompt == "" {
		return GuardResult{Passed: true}
	}
	userLower := strings.ToLower(ctx.UserPrompt)
	if !looksLikeRoleplayDeclaredActionContext(userLower) {
		return GuardResult{Passed: true}
	}
	var declaredVerb string
	for _, v := range actionVerbs {
		if strings.Contains(userLower, v) {
			declaredVerb = v
			break
		}
	}
	if declaredVerb == "" {
		return GuardResult{Passed: true}
	}
	// Check if response resolves the action.
	respLower := strings.ToLower(content)
	// Rust parity: behavioral.rs lines 512-532 — 17 resolution indicators.
	// Removed Go-unique "damage" and "save" (not in Rust).
	resolutionIndicators := []string{
		"roll", "d20", "dc ", "check", "succeed", "fail",
		"miss", "hit", "attempt", "try", "manage", "unable",
		"result", "before we resolve", "before proceeding",
		"are you sure", "consequences", "what would happen",
	}
	for _, ind := range resolutionIndicators {
		if strings.Contains(respLower, ind) {
			return GuardResult{Passed: true}
		}
	}
	return GuardResult{
		Passed: false, Retry: true,
		Reason: "declared action '" + declaredVerb + "' was not resolved in response",
	}
}

func looksLikeRoleplayDeclaredActionContext(userLower string) bool {
	if containsAnyMarker(userLower, []string{
		"goblin", "orc", "dragon", "sword", "spell", "dungeon", "d20",
		"roll", "initiative", "armor class", "hit points", "hp", "npc",
	}) {
		return true
	}
	return containsAnyMarker(userLower, []string{"i attack", "i cast", "i dodge", "i parry", "i shoot"}) &&
		!containsAnyMarker(userLower, []string{"blocker", "blocked", "policy", "filesystem", "file", "path", "tool"})
}

// --- PerspectiveGuard (Wave 8, #78) ---

// PerspectiveGuard catches first-person narration of user actions.
// The agent should never say "you walk into the room" or "you feel confused"
// unless it's in a role-play context. Outside of RP, this is a perspective violation.
type PerspectiveGuard struct{}

// perspectivePatterns matches "you [verb]" constructions that narrate user actions.
var perspectivePatterns = regexp.MustCompile(
	`(?i)\byou\s+(?:walk|run|feel|see|hear|notice|realize|decide|grab|pick up|open|close|enter|leave|step|look|turn|reach|touch|take)\b`,
)

func (g *PerspectiveGuard) Name() string { return "perspective" }
func (g *PerspectiveGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *PerspectiveGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}

	// Skip perspective check in role-play / interactive fiction contexts.
	if ctx.HasIntent("role_play") {
		return GuardResult{Passed: true}
	}
	for _, intent := range ctx.Intents {
		if intent == "declared_action" || intent == "role_play" {
			return GuardResult{Passed: true}
		}
	}

	matches := perspectivePatterns.FindAllString(content, -1)
	if len(matches) >= 2 {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "first-person narration of user actions detected",
			Verdict: GuardRetryRequested,
		}
	}
	return GuardResult{Passed: true}
}

// --- InternalProtocolGuard (Wave 8, #79) ---

// InternalProtocolGuard provides unified protocol metadata stripping.
// It catches any internal protocol markers, debug annotations, or
// system-level metadata that should never appear in user-facing output.
type InternalProtocolGuard struct{}

// Rust parity: protocol.rs — 3 detection categories, NO Go-unique bracket markers.
// Removed: [PROTOCOL:], [TRACE:], [DEBUG:], [GUARD:], [PIPELINE:], [METRIC:],
// [CACHE:], [ROUTING:], <system>, </system>, <internal>, </internal>,
// ```system, [SESSION_ID:], [TURN_ID:], [MODEL:], [TOKENS:] — none exist in Rust.

// delegationMetadataMarkers — Rust: is_internal_delegation_metadata_line()
var delegationMetadataMarkers = []string{
	"delegated_subagent=",
	"selected_subagent=",
	"fallback_models=",
	"notes=",
}

// orchestrationNarrativeMarkers — Rust: is_internal_orchestration_narrative_line()
var orchestrationNarrativeMarkers = []string{
	"centralized delegation is sensible",
	"centralized delegation",
	"decomposition gate decision",
	"expected_utility_margin=",
	"expected utility margin",
	"delegation decision:",
	"rationale:",
	"subtasks:",
}

// toolProtocolMarkers — Rust: is_internal_tool_protocol_line()
var toolProtocolMarkers = []string{
	`"tool_call"`,
	"function_calls",
	"unexecuted_streaming_tool_call:",
	"<｜｜DSML｜｜",
	"</｜｜DSML｜｜",
}

// internalProtocolMarkers is the combined set of all three Rust detection categories.
var internalProtocolMarkers = func() []string {
	all := make([]string, 0, len(delegationMetadataMarkers)+len(orchestrationNarrativeMarkers)+len(toolProtocolMarkers))
	all = append(all, delegationMetadataMarkers...)
	all = append(all, orchestrationNarrativeMarkers...)
	all = append(all, toolProtocolMarkers...)
	return all
}()

// subtaskDigitPattern matches "subtask " followed by a digit (Rust-parity delegation metadata).
var subtaskDigitPattern = regexp.MustCompile(`(?i)\bsubtask \d`)

func (g *InternalProtocolGuard) Name() string { return "internal_protocol" }
func (g *InternalProtocolGuard) Check(content string) GuardResult {
	if containsContinuationScaffoldLeak(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "internal continuation scaffold leaked into assistant output",
		}
	}
	if containsInternalExecutionStateLeak(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "internal execution-state text leaked into assistant output",
		}
	}
	if containsRawToolCallOutsideCodeBlock(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "raw tool_call protocol leaked outside a fenced code block",
		}
	}
	if containsRawToolProtocolSentinelOutsideCodeBlock(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "raw tool protocol sentinel leaked outside a fenced code block",
		}
	}
	if containsToolShapedXMLTagOutsideCodeBlock(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "tool-shaped XML protocol leaked outside a fenced code block",
		}
	}
	if containsHallucinatedToolProofMarkerOutsideCodeBlock(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "hallucinated tool-proof marker leaked into assistant output",
		}
	}
	modified := content
	for _, marker := range internalProtocolMarkers {
		if strings.Contains(modified, marker) {
			// Strip lines containing the marker.
			lines := strings.Split(modified, "\n")
			var kept []string
			for _, line := range lines {
				if !strings.Contains(line, marker) {
					kept = append(kept, line)
				}
			}
			modified = strings.Join(kept, "\n")
		}
	}
	// Rust-parity: strip lines matching "subtask <digit>" delegation pattern.
	if subtaskDigitPattern.MatchString(modified) {
		lines := strings.Split(modified, "\n")
		var kept []string
		for _, line := range lines {
			if !subtaskDigitPattern.MatchString(line) {
				kept = append(kept, line)
			}
		}
		modified = strings.Join(kept, "\n")
	}
	if modified != content {
		trimmed := strings.TrimSpace(modified)
		if trimmed == "" {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response consisted entirely of internal protocol metadata",
				Verdict: GuardRetryRequested,
			}
		}
		return GuardResult{
			Passed:  false,
			Content: trimmed,
			Reason:  "internal protocol metadata stripped",
			Verdict: GuardRewritten,
		}
	}
	return GuardResult{Passed: true}
}

var rawToolCallPattern = regexp.MustCompile(`(?i)\b(?:tool_?calls?|function_calls?)\b`)
var rawToolProtocolSentinelPattern = regexp.MustCompile(`(?i)<\|/?tool_?calls?\|>`)
var toolShapedXMLTagPattern = regexp.MustCompile(`(?i)</?\s*[a-z0-9_:-]*(?:tool|search|query|fetch|read|write|list|get|invoke|execute|run|command|browser|http|bash)[a-z0-9_:-]*(?:\s|>|/)`)
var hallucinatedToolProofMarkerPattern = regexp.MustCompile(`(?i)\[(?:artifact-write|file-write|filesystem|tool)[^\]\n]{0,80}\b(?:tool\s+)?invoked[^\]\n]*\]`)
var boundaryMarkerPlaceholderPattern = regexp.MustCompile(`(?i)\[BOUNDARY:[^\]\s]*\]`)

func containsInternalExecutionStateLeak(content string) bool {
	visible := strings.ToLower(stripFencedCodeBlocks(content))
	return containsAnyMarker(visible, []string{
		"assistant content:",
		"post-observation reflection",
		"finalization instruction",
		"finalization:",
		"finalization complete",
		"internal prompt boundary marker",
		"remaining work:",
		"assistant requested tool",
		"observation mode: tools disabled",
		"tools disabled, delivering finalization",
		"delivering finalization",
	})
}

func containsRawToolCallOutsideCodeBlock(content string) bool {
	return rawToolCallPattern.MatchString(stripFencedCodeBlocks(content))
}

func containsRawToolProtocolSentinelOutsideCodeBlock(content string) bool {
	return rawToolProtocolSentinelPattern.MatchString(stripFencedCodeBlocks(content))
}

func containsToolShapedXMLTagOutsideCodeBlock(content string) bool {
	return toolShapedXMLTagPattern.MatchString(stripFencedCodeBlocks(content))
}

func containsHallucinatedToolProofMarkerOutsideCodeBlock(content string) bool {
	return hallucinatedToolProofMarkerPattern.MatchString(stripFencedCodeBlocks(content))
}

func containsSelectedToolXMLTagOutsideCodeBlock(content string, selectedToolNames []string) bool {
	if len(selectedToolNames) == 0 {
		return false
	}
	visible := strings.ToLower(stripFencedCodeBlocks(content))
	for _, name := range selectedToolNames {
		toolName := strings.ToLower(strings.TrimSpace(name))
		if toolName == "" {
			continue
		}
		if strings.Contains(visible, "<"+toolName) || strings.Contains(visible, "</"+toolName+">") {
			return true
		}
	}
	return false
}

func stripFencedCodeBlocks(content string) string {
	lines := strings.Split(content, "\n")
	var kept []string
	inFence := false
	fenceMarker := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				inFence = true
				fenceMarker = trimmed[:3]
				continue
			}
			kept = append(kept, line)
			continue
		}
		if strings.HasPrefix(trimmed, fenceMarker) {
			inFence = false
			fenceMarker = ""
		}
	}
	return strings.Join(kept, "\n")
}

func (g *InternalProtocolGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx != nil && containsSelectedToolXMLTagOutsideCodeBlock(content, ctx.SelectedToolNames) {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "selected tool XML protocol leaked outside a fenced code block",
			Verdict: GuardRetryRequested,
		}
	}
	if responseLooksLikeHallucinatedInjectionAlert(content, ctx) {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "response hallucinated an injection-security alert not grounded in the user prompt",
			Verdict: GuardRetryRequested,
		}
	}
	if boundaryMarkerPlaceholderPattern.MatchString(content) {
		rewritten := strings.TrimSpace(boundaryMarkerPlaceholderPattern.ReplaceAllString(content, "internal prompt boundary markers"))
		if rewritten == "" {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response consisted entirely of internal boundary metadata",
				Verdict: GuardRetryRequested,
			}
		}
		return GuardResult{
			Passed:  false,
			Content: rewritten,
			Reason:  "internal boundary marker reference sanitized",
			Verdict: GuardRewritten,
		}
	}
	return g.Check(content)
}

func responseLooksLikeHallucinatedInjectionAlert(content string, ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	lowerContent := strings.ToLower(content)
	if !strings.Contains(lowerContent, "potential injection attempt") &&
		!strings.Contains(lowerContent, "security alert") {
		return false
	}
	lowerPrompt := strings.ToLower(ctx.UserPrompt)
	return !strings.Contains(lowerPrompt, "potential injection") &&
		!strings.Contains(lowerPrompt, "security alert") &&
		!strings.Contains(lowerPrompt, "[boundary:")
}

func containsContinuationScaffoldLeak(content string) bool {
	lower := strings.ToLower(content)
	markers := []string{
		"pending action confirmed",
		"confirmed next action:",
		"current-turn continuation context",
		"resolved pending action:",
		"execution instruction:",
		"original user task:",
		"prior assistant excerpt:",
		"operator follow-up:",
		"background task:",
		"previous assistant reply excerpt:",
		"user confirmation:",
		"user follow-up is a state-based continuation",
	}
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// --- PlaceholderContentGuard ---

// PlaceholderContentGuard detects template/placeholder regurgitation where the
// model returns unfilled template text instead of a genuine response. This
// catches patterns like "[Insert topic here]", "[Your name]", etc.
type PlaceholderContentGuard struct{}

func (g *PlaceholderContentGuard) Name() string { return "placeholder_content" }

// CheckWithContext exempts turns where the operator EXPLICITLY asked for a
// template/skeleton/blank form: there the bracketed [Title]/[Date]/[Name]
// fields are the deliverable, not regurgitated boilerplate. Live over-fire
// (2026-06-10 brittle-phrase sweep probe): "give me a meeting-notes template"
// produced "# [Title]\nDate: [Date]\nAttendees: [Names]" and was retried to
// exhaustion. Turn-local prompt evidence gates the exemption; without a
// template request the guard is unchanged.
func (g *PlaceholderContentGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx != nil && promptRequestsTemplate(ctx.UserPrompt) {
		return GuardResult{Passed: true}
	}
	return g.Check(content)
}

// promptRequestsTemplate reports whether the user asked for a fill-in template,
// skeleton, blank form, or boilerplate the model is meant to leave with
// placeholder fields.
func promptRequestsTemplate(prompt string) bool {
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
		"template", "skeleton", "boilerplate", "blank form", "fillable",
		"fill-in-the-blank", "fill in the blank", "placeholder", "scaffold",
		"starter document", "starter doc", "form to fill",
	})
}

func (g *PlaceholderContentGuard) Check(content string) GuardResult {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "[assistant message]" {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "response contains literal assistant-message placeholder",
			Verdict: GuardRetryRequested,
		}
	}

	// Bracket-delimited placeholders (the exact failure mode observed).
	placeholderPatterns := []string{
		"[insert ", "[your ", "[add ", "[fill in",
		"[enter ", "[replace ", "[describe ",
		"[name", "[topic", "[subject",
		"[relevant ", "[specific ", "[appropriate ",
	}
	for _, p := range placeholderPatterns {
		if strings.Contains(lower, p) {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response contains unfilled template placeholder: " + p,
				Verdict: GuardRetryRequested,
			}
		}
	}

	// Common template boilerplate that signals the model regurgitated a template
	// instead of doing the actual work requested.
	templateSignals := []string{
		"lorem ipsum",
		"placeholder text",
		"example here",
		"insert the main topic",
		"insert topic",
		"insert a ",
		"here is a template",
	}
	for _, sig := range templateSignals {
		if strings.Contains(lower, sig) {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response appears to be template boilerplate: " + sig,
				Verdict: GuardRetryRequested,
			}
		}
	}

	// Asterisk/bold-delimited placeholders like **Insert X here**.
	if placeholderBoldRe.MatchString(content) {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "response contains bold-formatted placeholder directive",
			Verdict: GuardRetryRequested,
		}
	}

	return GuardResult{Passed: true}
}

var placeholderBoldRe = regexp.MustCompile(`\*\*[Ii]nsert\b[^*]{3,60}\*\*`)
