package pipeline

import (
	"strings"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/textutil"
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
	// OperatorNote is what the OPERATOR is told when this disposition suppresses a real verifier
	// finding, appended to the delivered answer by markSuppressedVerifierConcern.
	//
	// It is a separate field from Reason on purpose. Reason is written for an RCA reading recorded
	// state ("would violate the R-TEOR-R boundary"); deriving operator-facing text from it would
	// mean matching on its wording, which is the technique this release removed from the loop.
	// Declaring the note here instead means a new suppression path cannot be added without stating
	// what the operator will see, so silence is not reachable by omission.
	//
	// Rule failing-loudly-requires-operator-visibility: recording a suppressed finding in
	// diagnostics is PULL, and assumes someone is looking. Turn 054fe3b7 recorded its suppression
	// correctly and the operator still saw a normal reply.
	OperatorNote string
	// ConcernAdjudicated marks a suppression that RESOLVED the verifier's doubt rather than
	// deferring on it: an adjudicator accepted the answer, or the finding was repaired from typed
	// evidence. Those answers are delivered unmarked, because there is no residual doubt to
	// disclose and a marker on a settled answer teaches the operator to ignore markers.
	//
	// A suppression sets EXACTLY ONE of this and OperatorNote. Two explicit fields rather than one
	// nullable note so that "say nothing" is always a decision a site made, never a field it
	// forgot.
	ConcernAdjudicated bool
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

// The live-web-evidence canned-MESSAGE builders (liveWebEvidenceBlockedOutcomeForGuardExhaustion,
// noSuccessfulWebReadToolCallBlocker, sourceDiscoveryToolSelected) were removed
// 2026-06-26 (all-in on shaping): guard exhaustion no longer substitutes a canned
// message. The web-evidence DETECTION helper (guardExhaustionIsLiveWebEvidenceGap)
// and the recovery/instruction helpers (failedSourceReadToolSummaries,
// selectedSourceReadTools) are retained — they feed RCA diagnostics and retry
// shaping, not a terminal canned substitution.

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
			return textutil.TruncateBytes(line, maxLineLen) + "..."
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
	// A sentence-count violation is NOT recovered: oneSentenceCorrectionOutcomeForGuardExhaustion
	// substituted the canned "I observed `X` in docs/testing." for the model's reply, against the
	// operator rule in blockedOutcomeForGuardExhaustion, and on a local route (no re-run, F28) it
	// replaced every such reply (correction_semantics 3/3 at c914f0db). The reply is delivered.
	return "", false
}

// guardExhaustionKind tells a caller which branch of the single delivery decision fired.
type guardExhaustionKind int

const (
	guardExhaustionNone guardExhaustionKind = iota
	guardExhaustionRecovered
	guardExhaustionBlocked
)

// deliverGuardExhaustionOutcome is the SINGLE decision (the answer-fidelity delivery
// chokepoint) for what a guard-exhausted turn delivers: a typed-evidence recovery when one
// exists AND carries readable content, otherwise the honest blocked outcome. It NEVER
// fabricates canned text — both branches derive from the guard result, and a recovery that is
// raw machine noise (browser snapshot / transport / [ref=eN]) is declined in favor of the
// honest blocker rather than shipped over the withheld answer (audit Group C). Every
// guard-exhaustion delivery path (inference-helper and verifier-retry) routes through here so a
// new stage cannot silently reintroduce a canned-over-content regression; callers switch on
// kind for their path-specific RCA instrumentation.
func deliverGuardExhaustionOutcome(result ApplyResult, ctx *GuardContext) (content string, kind guardExhaustionKind) {
	if recovered, ok := recoveredOutcomeForGuardExhaustion(result, ctx); ok && !agenttools.ToolOutputLacksReadableContent(recovered) {
		return recovered, guardExhaustionRecovered
	}
	if blocked, ok := blockedOutcomeForGuardExhaustion(result, ctx); ok {
		return blocked, guardExhaustionBlocked
	}
	return "", guardExhaustionNone
}
