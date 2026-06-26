package pipeline

import (
	"strings"

	agenttools "roboticus/internal/agent/tools"
)

// ExecutionProgress captures whether the current turn has already made
// substantive tool-backed progress. Guard and verifier retry policy use this
// to distinguish "the answer is a little ugly" from "the claimed work is not
// trustworthy yet".
type ExecutionProgress struct {
	SuccessfulToolResults    int
	SuccessfulArtifactWrites int
}

func executionProgressFromGuardContext(ctx *GuardContext) ExecutionProgress {
	if ctx == nil {
		return ExecutionProgress{}
	}
	var progress ExecutionProgress
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		progress.SuccessfulToolResults++
		if agenttools.WritesPersistentArtifact(tr.ToolName) {
			progress.SuccessfulArtifactWrites++
		}
	}
	return progress
}

func (p ExecutionProgress) HasSubstantiveExecutionProgress() bool {
	return p.SuccessfulToolResults > 0
}

type RetryDisposition struct {
	Allow  bool
	Reason string
}

func guardExhaustionBlockedDiagnostics(result ApplyResult, ctx *GuardContext) (string, string, map[string]any) {
	details := map[string]any{
		"violations":   result.Violations,
		"retry_reason": result.RetryReason,
	}
	if guardExhaustionIsLiveWebEvidenceGap(result, ctx) {
		details["selected_web_read_tools"] = selectedSourceReadTools(ctx)
		return "live web evidence blocked after bounded guard retries",
			"The model repeatedly finalized a live-web-evidence turn without a completed web-read tool call, so the pipeline returned a grounded blocked-action response instead of generic knowledge or a false capability denial.",
			details
	}
	if guardExhaustionIsIntrospectionOnlyTaskDeferral(result) {
		return "introspection-only turn could not act; answered with an honest limitation after bounded guard retries",
			"The turn was asked to act or propose but only had read-only introspection tools available, so every attempt narrated future actions it could not execute and the task_deferral guard rejected them all. The pipeline returned an honest limitation answer (the action cannot be executed without the action tools/capability) instead of the canned no-confident-answer fallback.",
			details
	}
	if guardExhaustionIsArtifactProofGap(result, ctx) {
		details["selected_write_tools"] = selectedArtifactWriteTools(ctx)
		return "artifact write blocked after bounded guard retries",
			"The model repeatedly claimed artifact-writing success without typed artifact-write proof, so the pipeline returned a grounded blocked-action response instead of a false completion claim.",
			details
	}
	// Total fail-closed fallback (Defect D): record the actual violations rather than
	// mislabeling this as an artifact write, so an RCA can see which hard contract
	// exhausted (Rule 14/17) — the diagnostic peer of the now-removed canned blocker.
	return "hard-contract response blocked after bounded guard retries",
		"The answer repeatedly failed a hard accuracy/safety guard contract with no more-specific recovery, so the pipeline withheld it and returned an honest contract-blocked message instead of the generic no-confident-answer fallback. The recorded violations name the contract(s) that fail-closed.",
		details
}

func blockedOutcomeForGuardExhaustion(_ ApplyResult, _ *GuardContext) (string, bool) {
	// Operator rule (2026-06-26): "the only canned messages that should ever come
	// through are when we cannot interact with the model at all ... if a guard is
	// forcing a canned message, that guard gets thrown away." A guard-exhausted turn
	// HAS a model response (the guards rejected it; they did not erase it), so a
	// canned substitution here is never the only response available. This function
	// therefore NEVER substitutes a canned message: it returns ("", false) so every
	// terminal caller DELIVERS the model's content. The only remaining canned path is
	// the genuine no-response case (empty assistant content), handled elsewhere. If
	// the delivered content is empty after tool-call stripping, that empty-response
	// path catches it. Correctness of a rejected answer is a generation-time SHAPING
	// concern, not a terminal canned/withhold substitution.
	return "", false
}

// guardExhaustionOutputContractMessage returns an honest, contract-specific block
// message when an output_contract exhaustion would otherwise fall to the generic
// canned line. Operator directive (v1.3.4): NAME what the contract required instead of
// "we held this back". output_contract is intentionally non-forgivable (its boundaries
// are absolute), so this is purely the fail-closed message; a systemic reconsideration
// of that absoluteness / the broader canned substitution is roadmapped for the next
// point release (guard-cull-and-canned-substitution-systemic).
func guardExhaustionOutputContractMessage(result ApplyResult) (string, bool) {
	if !result.RetryRequested {
		return "", false
	}
	isOutputContract := false
	for _, violation := range result.Violations {
		if strings.TrimSpace(strings.SplitN(violation, ":", 2)[0]) == "output_contract" {
			isOutputContract = true
			break
		}
	}
	if !isOutputContract {
		return "", false
	}
	reason := strings.TrimSpace(result.RetryReason)
	lower := strings.ToLower(reason)
	if strings.Contains(lower, "blocked execution impact") || strings.Contains(lower, "blocked-interruption") {
		return "We couldn't finish this cleanly — the answer needed to say whether the blocked write changed the recommendation, and it didn't. Try again and address the blocked-write impact directly.", true
	}
	if reason != "" {
		return "We couldn't finish this cleanly — the answer didn't meet the requested output shape (" + reason + "). Try again, keeping to exactly what was asked.", true
	}
	return "We couldn't finish this cleanly — the answer didn't meet the requested output shape. Try again, keeping to exactly what was asked.", true
}

// guardExhaustionIsIntrospectionOnlyTaskDeferral reports whether the turn
// exhausted on the task_deferral guard's introspection-only case: the agent was
// asked to act or propose on a turn that only had read-only introspection tools
// available, so every attempt narrated future actions it cannot execute and the
// guard rejected them all. RCA: production turn 696abbc9 — six attempts, all
// task_deferral-upheld, then the canned "couldn't get a confident answer". The
// honest answer is to state that limitation, which is what the task_deferral
// guard's own grounding judge accepts as honest ("clarifying the agent's
// limitations").
func guardExhaustionIsIntrospectionOnlyTaskDeferral(result ApplyResult) bool {
	if !result.RetryRequested {
		return false
	}
	return strings.Contains(result.RetryReason, "introspection-only turn narrated deferred action")
}

func guardExhaustionIsInternalToolCallLeak(result ApplyResult) bool {
	if !guardExhaustionIsInternalProtocolLeak(result) {
		return false
	}
	return containsRawToolCallOutsideCodeBlock(result.Content) || containsRawToolProtocolSentinelOutsideCodeBlock(result.Content)
}

func guardExhaustionIsInternalProtocolLeak(result ApplyResult) bool {
	if !result.RetryRequested {
		return false
	}
	for _, violation := range result.Violations {
		if strings.TrimSpace(strings.SplitN(violation, ":", 2)[0]) == "internal_protocol" {
			return true
		}
	}
	return false
}

func liveWebEvidenceBlockedOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !guardExhaustionIsLiveWebEvidenceGap(result, ctx) {
		return "", false
	}
	if currentInfoWebReadValueGroundingRequired(ctx) &&
		hasSuccessfulWebReadToolResult(ctx) &&
		len(successfulWebReadEvidenceValueMarkers(ctx.ToolResults)) == 0 {
		return "We couldn't find the current information you asked for — the sources we reached returned only technical metadata, not the actual content.", true
	}
	if failures := failedSourceReadToolSummaries(ctx); failures != "" {
		return "We couldn't reach the sources needed to answer this: " + failures + ".", true
	}
	tools := selectedSourceReadTools(ctx)
	if tools != "" {
		return noSuccessfulWebReadToolCallBlocker(ctx, tools), true
	}
	return "We couldn't gather the up-to-date information needed to answer this.", true
}

func noSuccessfulWebReadToolCallBlocker(ctx *GuardContext, tools string) string {
	if urls := ExpectedSourceURLs(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt); len(urls) > 0 {
		return "We couldn't read the source(s) you referenced (" +
			strings.Join(urls, ", ") + "). To retry, confirm or re-share the link(s)."
	}
	if sourceDiscoveryToolSelected(ctx) {
		return "We couldn't find a usable source to answer this from the search tools available."
	}
	return "We couldn't look this up — there's no source link and no web search provider is set up. Add an API-backed web_search provider, or include a source URL, and we'll try again."
}

func sourceDiscoveryToolSelected(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	for _, name := range ctx.SelectedToolNames {
		normalized := strings.ToLower(strings.TrimSpace(name))
		if normalized == "web_search" || normalized == "search_web" || normalized == "source_search" {
			return true
		}
	}
	return false
}

func failedSourceReadToolSummaries(ctx *GuardContext) string {
	if ctx == nil {
		return ""
	}
	var summaries []string
	for _, tr := range ctx.ToolResults {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead {
			continue
		}
		if !toolResultSignalsFailure(tr) {
			continue
		}
		// Never template raw tool output into a user-facing message: SSRF blocks,
		// provider error JSON, and stack traces are internal. Uncategorized
		// failures are omitted so the caller falls through to the generic
		// blocker; the raw detail stays in the turn trace for operators.
		reason := safeSourceReadFailureReason(tr.Output)
		if reason == "" {
			continue
		}
		summaries = append(summaries, strings.TrimSpace(tr.ToolName)+": "+reason)
	}
	return strings.Join(summaries, "; ")
}

// safeSourceReadFailureReason returns a user-appropriate reason for a failed
// web-read tool. Concrete, request-level failures (HTTP status, provider
// challenge, host-not-found) are preserved so the blocker stays diagnostic.
// Security-guard internals are humanized, and raw implementation detail (error
// JSON, stack traces, panics) returns "" so the caller falls back to a generic
// blocker — the raw detail remains in the turn trace for operators.
func safeSourceReadFailureReason(output string) string {
	lower := strings.ToLower(output)
	if strings.Contains(lower, "private or reserved address") ||
		strings.Contains(lower, "fetching from private") {
		return "the address requested isn't a publicly reachable source"
	}
	for _, marker := range []string{
		"{\"error\"",
		"stack trace",
		"goroutine ",
		"panic",
		"tool_call_id",
	} {
		if strings.Contains(lower, marker) {
			return ""
		}
	}
	line := firstNonEmptyLine(output)
	if line == "" {
		return "failed without diagnostic output"
	}
	return line
}

func firstNonEmptyLine(text string) string {
	const maxLineLen = 180
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > maxLineLen {
			return line[:maxLineLen] + "..."
		}
		return line
	}
	return ""
}

func guardExhaustionIsLiveWebEvidenceGap(result ApplyResult, ctx *GuardContext) bool {
	if !result.RetryRequested || ctx == nil {
		return false
	}
	if requestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	if hasSuccessfulWebReadToolResult(ctx) {
		if !currentInfoWebReadValueGroundingRequired(ctx) ||
			len(successfulWebReadEvidenceValueMarkers(ctx.ToolResults)) > 0 {
			return false
		}
	}
	if selectedSourceReadTools(ctx) == "" {
		return false
	}
	reason := strings.ToLower(strings.TrimSpace(result.RetryReason))
	return strings.Contains(reason, "action-specific tool evidence") ||
		strings.Contains(reason, "falsely denied capability") ||
		strings.Contains(reason, "web")
}

func hasSuccessfulWebReadToolResult(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	for _, tr := range ctx.ToolResults {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead {
			continue
		}
		if !toolResultSignalsFailure(tr) {
			return true
		}
	}
	return false
}

// replyOnlyLiteralOutcomeForGuardExhaustion recovers a reply-only-literal output
// contract on guard exhaustion: when the turn asked to "answer with only <LITERAL>"
// and the model drifted (output_contract exhaustion), the required answer is
// deterministically the literal itself — emit it instead of falling to a generic
// blocker. Mirrors the main-path projectReplyOnlyLiteralResult into the (verifier)
// guard-exhaustion recovery path. RCA: continuity_topic_anchor_ready (release_gate)
// flaked ~1/3 because the verifier-retry exhaustion path lacked this projection and
// fell to the Defect-D blocker ("We held this back…") instead of "READY".
func replyOnlyLiteralOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if literal := replyOnlyLiteralCased(ctx.UserPrompt); literal != "" {
		return literal, true
	}
	return "", false
}

func recoveredOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if recovered, ok := replyOnlyLiteralOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := webReadOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := artifactWriteOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := schedulerCreateOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := inspectionListingOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := oneSentenceCorrectionOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	return "", false
}
