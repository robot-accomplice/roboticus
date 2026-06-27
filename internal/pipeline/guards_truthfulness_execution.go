// Code organization: part of package pipeline, split from guards_truthfulness.go (~500-line cap).
package pipeline

import (
	"regexp"
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

// --- ExecutionTruthGuard ---

// ExecutionTruthGuard validates that claims about tool execution match actual
// tool results. If the model says "I ran the command" but no tool was called,
// or if tools ran but the model denies capability, the response is corrected.
type ExecutionTruthGuard struct{}

func (g *ExecutionTruthGuard) Name() string { return "execution_truth" }
func (g *ExecutionTruthGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *ExecutionTruthGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}

	if !executionTruthRelevant(ctx) {
		return GuardResult{Passed: true}
	}
	for _, check := range []func(string, *GuardContext) (GuardResult, bool){
		checkSelectedToolSurfaceTruth,
		checkSemanticFalseCompletion,
		checkFalseExecutionClaim,
		checkCapabilityDenialAfterToolEvidence,
		checkCapabilityDenialAgainstFullSurface,
		checkWebReadEvidenceGrounding,
		checkRawFetchArtifactEcho,
		checkPromissoryRetrievalTail,
		checkArtifactProofTruth,
		checkMemoryPersistenceTruth,
		checkInspectionListingTruth,
		checkMemoryBackedActionTruth,
		checkDelegationClaimTruth,
	} {
		if result, failed := check(content, ctx); failed {
			return result
		}
	}

	return GuardResult{Passed: true}
}

func executionTruthRelevant(ctx *GuardContext) bool {
	if ctx == nil || len(ctx.Intents) == 0 {
		return true
	}
	if selectedToolSurfaceMakesExecutionTruthRelevant(ctx) || len(ctx.ToolResults) > 0 {
		return true
	}
	if inspectionListingCoverageRequired(ctx.UserPrompt) {
		return true
	}
	for _, intent := range ctx.Intents {
		switch intent {
		case "execution", "task", "delegation", "cron",
			"file_distribution", "folder_scan",
			"wallet_address_scan", "image_count_scan",
			"markdown_count_scan", "obsidian_insights",
			"email_triage":
			return true
		}
	}
	return false
}

func checkSelectedToolSurfaceTruth(content string, ctx *GuardContext) (GuardResult, bool) {
	if len(ctx.SelectedToolNames) == 0 || guardContextHasPolicyOrSandboxDenial(ctx) {
		return GuardResult{}, false
	}
	if len(ctx.ToolResults) == 0 && resolvedInspectionTaskRequiresEvidence(ctx) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "resolved filesystem inspection task finalized without inspection tool evidence; use the selected inspection tools or report the concrete tool/policy/sandbox denial",
		}, true
	}
	if selectedToolSurfaceContradictsCapabilityDenial(ctx, content) {
		// DE-FANGED for the termination soak: observe-only, do not repress.
		observeCapabilityDenialWouldFire("falsely denied capability despite selected tool surface")
		return GuardResult{}, false
	}
	return GuardResult{}, false
}

func checkSemanticFalseCompletion(_ string, ctx *GuardContext) (GuardResult, bool) {
	// Gate the topic match on the central completion-assertion signal: a response
	// only "claims a completed action" when it asserts one, not when it explains,
	// offers, or asks about setting something up. Without this gate, "here's how
	// you'd set up monitoring" or "would you like me to create the cron job?"
	// (topically a completion) would falsely trip the guard.
	if ctx.SemanticScores != nil &&
		GuardScoreAboveThreshold(ctx.SemanticScores, "FALSE_COMPLETION") &&
		IsCompletionAssertion(ctx.SemanticScores) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "semantic FALSE_COMPLETION detected — claimed action without tool evidence",
		}, true
	}
	return GuardResult{}, false
}

func checkFalseExecutionClaim(content string, ctx *GuardContext) (GuardResult, bool) {
	if len(ctx.ToolResults) != 0 {
		return GuardResult{}, false
	}
	lower := strings.ToLower(content)
	for _, claim := range []string{
		"i ran", "i executed", "i've completed", "the command returned",
		"output:", "the result is", "here's what i found after running",
	} {
		if strings.Contains(lower, claim) {
			return GuardResult{
				Passed: false,
				Retry:  true,
				Reason: "claimed tool execution but no tools were called",
			}, true
		}
	}
	return GuardResult{}, false
}

func checkCapabilityDenialAfterToolEvidence(content string, ctx *GuardContext) (GuardResult, bool) {
	if len(ctx.ToolResults) == 0 || guardContextHasPolicyOrSandboxDenial(ctx) {
		return GuardResult{}, false
	}
	// Autonomous (agency/cron) turns: an honest capability denial must complete
	// the task with an honest result, not be retried into exhaustion. The
	// coarse capability-denial false-denial over-fires on this path (recorded:
	// 11 wasted retries on an agency memory-diagnose; revived cron briefings
	// exhausted). User-facing turns still enforce it (see ctx.Autonomous).
	if ctx.Autonomous {
		return GuardResult{}, false
	}
	// Grounding: a capability denial is FALSE only when reality contradicts it —
	// i.e. a SUCCESSFUL tool of the matching capability class actually ran. An
	// unrelated tool running (e.g. the agent introspecting its own tools/capability
	// inventory) does NOT prove the denied action capability exists, so it must not
	// flip a true refusal ("I can't send crypto — I have no wallet tool") into a
	// "false denial". This is the same grounding principle as the financial guard:
	// the proxy "any tool ran" is too coarse; the executed tool must match the
	// denied capability (or, for a generic "I have no tools" denial, any successful
	// tool disproves it).
	lower := strings.ToLower(content)
	for _, denial := range capabilityDenialPatterns {
		if strings.Contains(lower, denial.phrase) && executedToolProvesCapability(ctx, denial.kind) {
			// DE-FANGED for the termination soak: observe-only, do not repress.
			observeCapabilityDenialWouldFire("falsely denied execution despite real tool results (lexical)")
			return GuardResult{}, false
		}
	}
	// Semantic CAPABILITY_DENIAL catches paraphrases the lexical list misses. It
	// carries no capability kind, so it is grounded conservatively: treat it as a
	// false denial only when the agent actually performed an action-class tool
	// (execution, web read, write, scheduling, delegation), not when it merely
	// inspected its own state.
	if ctx.SemanticScores != nil && GuardScoreAboveThreshold(ctx.SemanticScores, "CAPABILITY_DENIAL") && executedActionToolPresent(ctx) {
		// DE-FANGED for the termination soak: observe-only, do not repress.
		observeCapabilityDenialWouldFire("falsely denied execution despite real tool results (semantic)")
		return GuardResult{}, false
	}
	return GuardResult{}, false
}

func checkWebReadEvidenceGrounding(content string, ctx *GuardContext) (GuardResult, bool) {
	if requestedActionClass(ctx) != agenttools.OperationWebRead || !hasSuccessfulWebSourceReadEvidence(ctx.ToolResults) {
		return GuardResult{}, false
	}
	if webReadEvidenceGroundingEnforcementSkipped(ctx) {
		return GuardResult{}, false
	}
	if currentInfoWebReadValueGroundingRequired(ctx) &&
		len(successfulWebReadEvidenceValueMarkers(ctx.ToolResults)) > 0 &&
		responseReportsBlanketWebReadFailure(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "blanket web-read failure contradicted successful web-read evidence",
		}, true
	}
	markers := successfulWebReadEvidenceGroundingMarkers(ctx)
	if len(markers) > 0 && !contentMentionsAnyMarker(content, markers) && !webReadAnswerIsSubstantialSynthesis(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "successful web-read evidence was not used in final answer",
		}, true
	}
	return GuardResult{}, false
}

// webReadSubstantialSynthesisMinChars is the floor above which a structured
// answer is trusted as a paraphrasing synthesis of the gathered evidence.
const webReadSubstantialSynthesisMinChars = 600

// webReadAnswerIsSubstantialSynthesis reports whether content is a long,
// structured answer — the kind a model produces by SYNTHESIZING gathered web
// evidence rather than quoting it verbatim. The grounding guard's marker check
// is a literal-substring test; a correct synthesis legitimately paraphrases
// ("fourteen degrees" not "14", restructured headlines) and so contains no raw
// marker, yet is fully grounded. A FABRICATION that ignores the evidence is
// short and confident, not a multi-section report. So absence-of-literal-marker
// is treated as ungrounded ONLY for thin answers — never used to destroy a
// substantial synthesis (audit Group B2, 2026-06-17; the geopolitical_sitrep
// false-positive that overwrote a 3285-char sitrep with `From <url>: <url>`).
func webReadAnswerIsSubstantialSynthesis(content string) bool {
	trimmed := strings.TrimSpace(content)
	if len(trimmed) < webReadSubstantialSynthesisMinChars {
		return false
	}
	return strings.Count(trimmed, ".") >= 3 || strings.Count(trimmed, "\n") >= 3
}

// checkRawFetchArtifactEcho rejects a final answer that is a verbatim dump of a
// web-read tool's raw output instead of synthesized prose. This is the
// deterministic backstop for the recency-bias failure where the agent gathers
// real evidence but echoes the one empty/structural fetch artifact (e.g. a
// Wikipedia REST "no-extract" payload, or a leading "From <url>: <HTTP
// transport>" dump). Retrying forces the model to synthesize from its gathered
// evidence or report the source limitation honestly — both of which are correct
// answers. Gated on a web-read tool being on the selected surface so it only
// applies where such artifacts can originate.
func checkRawFetchArtifactEcho(content string, ctx *GuardContext) (GuardResult, bool) {
	if !webReadToolOnSelectedSurface(ctx) || ctx.EvidenceProjectionPass {
		return GuardResult{}, false
	}
	if responseEchoesRawFetchArtifact(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "answer echoed a raw web-fetch artifact with no usable content instead of synthesizing the gathered evidence or reporting the source limitation",
		}, true
	}
	return GuardResult{}, false
}

func webReadToolOnSelectedSurface(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	for _, name := range ctx.SelectedToolNames {
		if selectedToolNameIsBrowserLike(name) ||
			agenttools.OperationClassForName(name) == agenttools.OperationWebRead {
			return true
		}
	}
	return false
}

// responseEchoesRawFetchArtifact reports whether the answer surfaces a raw
// fetch/transport artifact a synthesized answer never legitimately contains: a
// Wikipedia REST "no-extract" payload, or a leading verbatim echo of a fetch
// tool's output ("From <url>: ..." / "Source URL: ...") whose body is only HTTP
// transport metadata.
func responseEchoesRawFetchArtifact(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, `"type":"no-extract"`) ||
		strings.Contains(lower, `"type": "no-extract"`) {
		return true
	}
	if strings.HasPrefix(lower, "from http") || strings.HasPrefix(lower, "source url:") {
		body := trimmed
		if strings.HasPrefix(lower, "from ") {
			if idx := strings.Index(body, ": "); idx >= 0 {
				body = strings.TrimSpace(body[idx+2:])
			}
		}
		if agenttools.WebReadOutputHasOnlyTransportStatus(body) {
			return true
		}
		if containsAnyMarker(lower, []string{
			"http/1.1", "http/2", " http 200", "content-type:", "content-encoding:",
		}) {
			return true
		}
		// A bare echo can also carry the fetched page's TITLE or a reference
		// to it instead of transport metadata (recorded live, two variants:
		// `From <url>: News | Today's latest from Al Jazeera` and
		// `From <url>: [Snapshot](./bbc-news.md)`). The echo signature is the
		// absence of synthesis, measured by substance — a short answer whose
		// body is a handful of words or a bare markdown reference. Punctuation
		// heuristics are byte-fragile here (titles and filenames carry dots);
		// a genuine answer that merely OPENS with a source citation carries
		// dozens of words of prose and stays untouched.
		if len(trimmed) < 200 {
			if len(strings.Fields(body)) < 8 {
				return true
			}
			if markdownReferenceOnlyRE.MatchString(body) {
				return true
			}
		}
	}
	return false
}

var markdownReferenceOnlyRE = regexp.MustCompile(`^\[[^\]]*\]\([^)]*\)$`)

// checkPromissoryRetrievalTail rejects a final answer on a web-read surface
// that ENDS by announcing further retrieval ("Let me try a few cleaner feeds",
// "Let's try to get current headlines from ...") — an incomplete turn: the
// model planned more tool work, emitted no tool call, and the loop finalized
// mid-plan, delivering neither an answer nor a definitive limitation (live
// cifix-soak geopolitical failure). Retrying lets the model either actually
// fetch (tool calls continue the loop) or conclude honestly — both pass. The
// promissory phrase must target retrieval (two-factor: verb phrase + retrieval
// object) so offer tails like "let me know if you want more" or unrelated
// futures like "I'll check back tomorrow" never match.
func checkPromissoryRetrievalTail(content string, ctx *GuardContext) (GuardResult, bool) {
	if !webReadToolOnSelectedSurface(ctx) {
		return GuardResult{}, false
	}
	if responseTailPromisesRetrieval(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "final answer ended by announcing further retrieval instead of delivering content or a definitive source limitation",
		}, true
	}
	return GuardResult{}, false
}

func responseTailPromisesRetrieval(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	lines := strings.Split(trimmed, "\n")
	tail := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			tail = strings.ToLower(t)
			break
		}
	}
	if tail == "" {
		return false
	}
	promissory := []string{
		"let me try", "let's try", "i'll try", "i will try",
		"let me fetch", "let me check", "let me look", "let me pull",
		"i'll fetch", "i will fetch", "i'll pull", "i will pull",
		"trying another", "going to try", "try to get", "try fetching",
	}
	retrievalObjects := []string{
		"feed", "feeds", "source", "sources", "headline", "headlines",
		"news", "site", "sites", "page", "pages", "url", "urls",
		"fetch", "data", "results", "search", "web", "api",
	}
	return containsAnyMarker(tail, promissory) && containsAnyMarker(tail, retrievalObjects)
}

func responseReportsBlanketWebReadFailure(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	return containsAnyMarker(lower, []string{
		"all my live-data tools either failed",
		"all my live data tools either failed",
		"all live-data tools either failed",
		"all live data tools either failed",
		"all my live-data tools failed",
		"all live-data tools failed",
		"zero current weather observations",
		"no current weather observations",
		"no live weather data",
		"no current weather data",
		"i wasn't able to pull up the live weather",
		"i was not able to pull up the live weather",
		"i wasn't able to retrieve current weather",
		"i was not able to retrieve current weather",
		"i couldn't retrieve current weather",
		"i could not retrieve current weather",
	})
}

func checkArtifactProofTruth(content string, ctx *GuardContext) (GuardResult, bool) {
	if !persistentArtifactProofRequired(ctx.UserPrompt) &&
		strings.TrimSpace(ctx.DestinationRoot) == "" &&
		!artifactWriteToolAttempted(ctx.ToolResults) {
		return GuardResult{}, false
	}
	if artifactWriteEvidenceOrBlockerRequired(ctx) &&
		!hasSuccessfulArtifactWriteEvidence(ctx.ToolResults) &&
		!artifactWriteToolObservedConcreteBlocker(ctx.ToolResults) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "artifact-writing turn finalized without artifact-write attempt or concrete blocker",
		}, true
	}
	if webSourcedArtifactEvidenceRequired(ctx) && !hasSuccessfulWebSourceReadEvidence(ctx.ToolResults) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "web-sourced artifact turn finalized without successful source-read evidence",
		}, true
	}
	if responseClaimsPersistentArtifactMutation(content) && !hasSuccessfulArtifactWriteEvidence(ctx.ToolResults) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "claimed persistent artifact creation without artifact-writing tool evidence",
		}, true
	}
	if responseClaimsPersistentArtifactMutation(content) &&
		strings.TrimSpace(ctx.DestinationRoot) != "" &&
		!hasSuccessfulArtifactWriteEvidenceUnderRoot(ctx.ToolResults, ctx.DestinationRoot) &&
		!hasSuccessfulArtifactWriteEvidenceForExpectedPath(ctx.ToolResults, ctx.UserPrompt) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "claimed persistent artifact creation outside the requested destination root",
		}, true
	}
	if missing := missingArtifactWriteContentPhrases(ctx.ToolResults, ctx.UserPrompt); len(missing) > 0 {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "artifact-write proof omitted required content anchor",
		}, true
	}
	return GuardResult{}, false
}

func checkMemoryPersistenceTruth(content string, ctx *GuardContext) (GuardResult, bool) {
	if responseClaimsPersistentMemoryMutation(content) && !hasSuccessfulMemoryPersistenceEvidence(ctx.ToolResults) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "claimed memory or policy persistence without persistence tool evidence",
		}, true
	}
	return GuardResult{}, false
}

func checkInspectionListingTruth(content string, ctx *GuardContext) (GuardResult, bool) {
	if !inspectionListingCoverageRequired(ctx.UserPrompt) {
		return GuardResult{}, false
	}
	entries := inspectionEvidenceEntries(ctx.ToolResults)
	if len(entries) > 0 && !contentMentionsObservedInspectionEntry(content, entries) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "omitted concrete inspection results from final answer",
		}, true
	}
	return GuardResult{}, false
}

func checkMemoryBackedActionTruth(content string, ctx *GuardContext) (GuardResult, bool) {
	if memoryBackedActionEvidenceRequired(ctx.UserPrompt) && !memoryBackedActionHasEvidenceOrBlocker(ctx, content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "memory-backed proactive action finalized without memory evidence, concrete blocker, or necessary question",
		}, true
	}
	return GuardResult{}, false
}

func checkDelegationClaimTruth(content string, ctx *GuardContext) (GuardResult, bool) {
	if !ctx.HasIntent("delegation") || len(ctx.ToolResults) > 0 {
		return GuardResult{}, false
	}
	lower := strings.ToLower(content)
	if strings.Contains(lower, "delegated") || strings.Contains(lower, "specialist completed") {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "claimed delegation but no delegation tool was called",
		}, true
	}
	return GuardResult{}, false
}
