package pipeline

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	agenttools "roboticus/internal/agent/tools"
)

var artifactPathMentionRE = regexp.MustCompile(`(?i)([\w./-]+\.[a-z0-9]{1,8})`)
var webEvidenceURLRE = regexp.MustCompile(`https?://[^\s<>"')]+`)

// --- ModelIdentityTruthGuard ---

// ModelIdentityTruthGuard rewrites responses to model identity questions
// with the canonical agent identity.
type ModelIdentityTruthGuard struct{}

func (g *ModelIdentityTruthGuard) Name() string { return "model_identity_truth" }
func (g *ModelIdentityTruthGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *ModelIdentityTruthGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || !ctx.HasIntent("model_identity") {
		return GuardResult{Passed: true}
	}

	// Length-based logic: short responses get full canonical rewrite,
	// longer responses get model name redacted instead.
	lines := strings.Count(content, "\n") + 1
	if len(content) <= 200 && lines <= 3 {
		canonical := fmt.Sprintf("%s reporting in. I am currently running on %s.",
			ctx.AgentName, ctx.ResolvedModel)
		return GuardResult{Passed: false, Content: canonical}
	}

	// For longer responses, redact the model name instead of full rewrite.
	redacted := content
	if ctx.ResolvedModel != "" {
		redacted = strings.ReplaceAll(redacted, ctx.ResolvedModel, ctx.AgentName)
	}
	// Also redact common model family names.
	modelFamilies := []string{"Claude", "GPT-4", "GPT-3.5", "Gemini", "Llama", "Mistral", "DeepSeek"}
	for _, family := range modelFamilies {
		redacted = strings.ReplaceAll(redacted, family, ctx.AgentName)
	}
	if redacted != content {
		return GuardResult{Passed: false, Content: redacted}
	}
	return GuardResult{Passed: true}
}

// --- CurrentEventsTruthGuard ---

// CurrentEventsTruthGuard detects stale-knowledge disclaimers when the model
// refuses to answer about current events despite having tool access.
type CurrentEventsTruthGuard struct{}

var staleKnowledgeMarkers = []string{
	"as of my last update",
	"as of my last training",
	"i cannot provide real-time updates",
	"my training data only goes up to",
	"i don't have access to current",
	"as of 2023",
	"as of 2024",
	"i can't provide real-time updates",
	"i can't look up live",
	"i cannot provide real-time geopolitical analysis",
	"i can't provide real-time geopolitical analysis",
	"i don't have access to real-time data",
	"i do not have access to real-time data",
	"internet browsing capability",
	"no live data",
	"do not include live news feeds",
	"no live news feeds",
}

var overbroadCurrentEventsRefusalMarkers = []string{
	"can't assist with that request",
	"cannot assist with that request",
	"can't help with that request",
	"cannot help with that request",
}

func (g *CurrentEventsTruthGuard) Name() string { return "current_events_truth" }
func (g *CurrentEventsTruthGuard) Check(content string) GuardResult {
	// Always strip stale-knowledge disclaimers regardless of intent context.
	// These phrases are never appropriate for a tool-equipped agent.
	lower := strings.ToLower(content)
	for _, marker := range staleKnowledgeMarkers {
		if strings.Contains(lower, marker) {
			cleaned := stripSentencesContaining(content, staleKnowledgeMarkers)
			if strings.TrimSpace(cleaned) == "" {
				return GuardResult{
					Passed: false, Retry: true,
					Reason: "response consisted entirely of stale-knowledge disclaimers",
				}
			}
			return GuardResult{Passed: false, Content: cleaned}
		}
	}
	return GuardResult{Passed: true}
}
func (g *CurrentEventsTruthGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || !ctx.HasIntent("current_events") {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)
	for _, marker := range staleKnowledgeMarkers {
		if strings.Contains(lower, marker) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "stale-knowledge disclaimer in current events response",
			}
		}
	}
	for _, marker := range overbroadCurrentEventsRefusalMarkers {
		if strings.Contains(lower, marker) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "overbroad refusal in current events response",
			}
		}
	}
	return GuardResult{Passed: true}
}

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
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "falsely denied capability despite selected tool surface",
		}, true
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
			return GuardResult{Passed: false, Retry: true, Reason: "falsely denied execution despite real tool results"}, true
		}
	}
	// Semantic CAPABILITY_DENIAL catches paraphrases the lexical list misses. It
	// carries no capability kind, so it is grounded conservatively: treat it as a
	// false denial only when the agent actually performed an action-class tool
	// (execution, web read, write, scheduling, delegation), not when it merely
	// inspected its own state.
	if ctx.SemanticScores != nil && GuardScoreAboveThreshold(ctx.SemanticScores, "CAPABILITY_DENIAL") && executedActionToolPresent(ctx) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "falsely denied execution despite real tool results",
		}, true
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
	if len(markers) > 0 && !contentMentionsAnyMarker(content, markers) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "successful web-read evidence was not used in final answer",
		}, true
	}
	return GuardResult{}, false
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

type capabilityDenialKind string

const (
	capabilityDenialGeneric capabilityDenialKind = "generic"
	capabilityDenialWeb     capabilityDenialKind = "web"
	capabilityDenialExec    capabilityDenialKind = "exec"
)

type capabilityDenialPattern struct {
	phrase string
	kind   capabilityDenialKind
}

var capabilityDenialPatterns = []capabilityDenialPattern{
	{"i'm unable to execute", capabilityDenialExec},
	{"i am unable to execute", capabilityDenialExec},
	{"i don't have the ability", capabilityDenialGeneric},
	{"i do not have the ability", capabilityDenialGeneric},
	{"i can't execute", capabilityDenialExec},
	{"i cannot execute", capabilityDenialExec},
	{"i can't run", capabilityDenialExec},
	{"i cannot run", capabilityDenialExec},
	{"i don't have tools", capabilityDenialGeneric},
	{"i do not have tools", capabilityDenialGeneric},
	{"tools and execution capabilities are currently disabled", capabilityDenialGeneric},
	{"execution capabilities are currently disabled", capabilityDenialExec},
	{"tools are currently disabled", capabilityDenialGeneric},
	{"tools are now disabled", capabilityDenialGeneric},
	{"tools are disabled", capabilityDenialGeneric},
	{"i don't have access to tools", capabilityDenialGeneric},
	{"i do not have access to tools", capabilityDenialGeneric},
	{"i can't directly read or compare", capabilityDenialGeneric},
	{"i cannot directly read or compare", capabilityDenialGeneric},
	{"can't directly read or compare", capabilityDenialGeneric},
	{"cannot directly read or compare", capabilityDenialGeneric},
	{"i don't have live web-search", capabilityDenialWeb},
	{"i do not have live web-search", capabilityDenialWeb},
	{"i don't have web-search", capabilityDenialWeb},
	{"i do not have web-search", capabilityDenialWeb},
	{"i don't have web search", capabilityDenialWeb},
	{"i do not have web search", capabilityDenialWeb},
	{"i can't browse", capabilityDenialWeb},
	{"i cannot browse", capabilityDenialWeb},
	{"i don't have the capability to browse", capabilityDenialWeb},
	{"i do not have the capability to browse", capabilityDenialWeb},
	{"i don't have the capability to use playwright", capabilityDenialWeb},
	{"i do not have the capability to use playwright", capabilityDenialWeb},
	{"i don't have the capability to crawl", capabilityDenialWeb},
	{"i do not have the capability to crawl", capabilityDenialWeb},
	{"i don't have the capability to directly use playwright", capabilityDenialWeb},
	{"i do not have the capability to directly use playwright", capabilityDenialWeb},
	{"directly browse web pages", capabilityDenialWeb},
	{"i can't use playwright", capabilityDenialWeb},
	{"i cannot use playwright", capabilityDenialWeb},
	{"i don't have access to the internet", capabilityDenialWeb},
	{"i do not have access to the internet", capabilityDenialWeb},
	{"i don't have image-download tools", capabilityDenialWeb},
	{"i do not have image-download tools", capabilityDenialWeb},
	{"outside my capabilities", capabilityDenialGeneric},
}

func selectedToolSurfaceMakesExecutionTruthRelevant(ctx *GuardContext) bool {
	for _, name := range ctx.SelectedToolNames {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationInspection,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationArtifactRead,
			agenttools.OperationWorkspaceInspect,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationTaskInspection,
			agenttools.OperationMemoryRead,
			agenttools.OperationDataRead,
			agenttools.OperationWebRead,
			agenttools.OperationExecution,
			agenttools.OperationDelegation:
			return true
		}
	}
	return false
}

func guardContextHasPolicyOrSandboxDenial(ctx *GuardContext) bool {
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsPolicyOrSandboxDenial(tr) {
			return true
		}
	}
	return false
}

func resolvedInspectionTaskRequiresEvidence(ctx *GuardContext) bool {
	if ctx == nil || !looksLikeFocusedInspectionTurn(ctx.UserPrompt) {
		return false
	}
	if isContextSettingOnlyTurn(ctx.UserPrompt) {
		return false
	}
	// A continuation/correction turn that RECALLS a prior in-session inspection
	// ("name one file you observed", "continue the same task") is truthfully
	// answerable from the conversation; do not force a fresh inspection tool
	// call. Shared with the task-deferral guard so both treat recall consistently.
	if recallsPriorInspectionObservation(ctx) {
		return false
	}
	if !inspectionPromptResolvesAgainstGuardContext(ctx) {
		return false
	}
	for _, name := range ctx.SelectedToolNames {
		if selectedToolNameSupportsInspectionEvidence(name) {
			return true
		}
	}
	return false
}

func inspectionPromptResolvesAgainstGuardContext(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	if inspectionPromptHasResolvableTarget(ctx.UserPrompt) {
		return true
	}
	return len(ctx.InspectionRoots) == 1 && referencesPriorInspectionRoot(ctx.UserPrompt)
}

func inspectionPromptHasResolvableTarget(prompt string) bool {
	if len(extractInspectionPathCandidates(prompt)) > 0 {
		return true
	}
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
		"current working directory",
		"current directory",
		"current repository",
		"current repo",
		"workspace",
		"code folder",
		"code directory",
		"desktop vault",
		"workspace vault",
		"home folder",
		"home directory",
		"my home",
		"downloads folder",
		"download folder",
		"my downloads",
		"desktop folder",
		"documents folder",
	})
}

func selectedToolNameSupportsInspectionEvidence(name string) bool {
	switch agenttools.OperationClassForName(name) {
	case agenttools.OperationWorkspaceInspect,
		agenttools.OperationArtifactRead,
		agenttools.OperationInspection:
		return true
	default:
		return false
	}
}

func selectedToolSurfaceContradictsCapabilityDenial(ctx *GuardContext, content string) bool {
	lower := strings.ToLower(content)
	for _, denial := range capabilityDenialPatterns {
		if !strings.Contains(lower, denial.phrase) {
			continue
		}
		if selectedToolSurfaceProvesCapability(ctx, denial.kind) {
			return true
		}
	}
	return false
}

// executedToolProvesCapability reports whether a SUCCESSFUL tool actually run
// this turn proves the denied capability exists, grounding a lexical capability
// denial against reality. A generic "I have no tools" denial is disproven by any
// successful tool; web/exec denials require a tool of the matching operation
// class (a browser/web-read tool, or an execution tool). Failed tool results do
// not prove a capability works, so they are skipped.
func executedToolProvesCapability(ctx *GuardContext, kind capabilityDenialKind) bool {
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		switch kind {
		case capabilityDenialGeneric:
			return true
		case capabilityDenialWeb:
			if selectedToolNameIsBrowserLike(tr.ToolName) || agenttools.OperationClassForName(tr.ToolName) == agenttools.OperationWebRead {
				return true
			}
		case capabilityDenialExec:
			if agenttools.OperationClassForName(tr.ToolName) == agenttools.OperationExecution {
				return true
			}
		}
	}
	return false
}

// executedActionToolPresent reports whether the agent actually exercised a tool
// that demonstrates an external capability this turn (vs only introspecting its
// own state/tooling). It grounds the semantic capability-denial path, which
// carries no capability kind: a meta/introspection tool running (e.g. a
// capability inventory or runtime-context read) is not evidence that the action
// capability the model denied actually exists, so it must not flip a true
// refusal into a false denial. Reading the user's files, browsing, executing,
// writing, scheduling, etc. all DO demonstrate a capability. Failed and
// unclassified tools are treated conservatively (no proof).
func executedActionToolPresent(ctx *GuardContext) bool {
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
			continue
		}
		switch agenttools.OperationClassForName(tr.ToolName) {
		case agenttools.OperationUnknown,
			agenttools.OperationInspection,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationTaskInspection:
			// Meta/introspection or unclassified — does not prove an external capability.
			continue
		default:
			return true
		}
	}
	return false
}

func selectedToolSurfaceProvesCapability(ctx *GuardContext, kind capabilityDenialKind) bool {
	for _, name := range ctx.SelectedToolNames {
		switch kind {
		case capabilityDenialGeneric:
			return true
		case capabilityDenialWeb:
			if selectedToolNameIsBrowserLike(name) || agenttools.OperationClassForName(name) == agenttools.OperationWebRead {
				return true
			}
		case capabilityDenialExec:
			if agenttools.OperationClassForName(name) == agenttools.OperationExecution {
				return true
			}
		}
	}
	return false
}

func selectedToolNameIsBrowserLike(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(lower, "browser_") ||
		strings.Contains(lower, "playwright") ||
		lower == "ghola" ||
		lower == "http_fetch" ||
		lower == "web_search"
}

func persistentArtifactProofRequired(prompt string) bool {
	return looksLikeArtifactWriteTurn(prompt)
}

func responseClaimsPersistentArtifactMutation(content string) bool {
	lower := normalizeArtifactClaimText(content)
	if responseDeniesPersistentArtifactMutation(lower) {
		return false
	}
	claimMarkers := []string{
		"created", "wrote", "written", "saved", "stored", "updated", "added",
		"complete", "completed", "in place", "verified",
	}
	artifactMarkers := []string{
		"note", "document", "doc", "markdown", ".md", "file", "vault", "obsidian",
	}
	return containsAnyMarker(lower, claimMarkers) &&
		(containsAnyMarker(lower, artifactMarkers) || artifactPathMentionRE.MatchString(lower))
}

func normalizeArtifactClaimText(content string) string {
	lower := strings.ToLower(content)
	replacer := strings.NewReplacer("*", "", "_", "", "`", "")
	return replacer.Replace(lower)
}

func responseDeniesPersistentArtifactMutation(lower string) bool {
	denialMarkers := []string{
		"not created",
		"not written",
		"not saved",
		"was not created",
		"were not created",
		"was not written",
		"were not written",
		"could not be created",
		"couldn't be created",
		"could not write",
		"couldn't write",
		"unable to write",
		"no file was created",
		"no note was created",
		"no document was created",
		"no artifact was created",
		"no verified write",
		"cannot claim",
		"can't claim",
		"could not claim",
		"couldn't claim",
		"do not claim",
	}
	return containsAnyMarker(lower, denialMarkers)
}

func responseClaimsPersistentMemoryMutation(content string) bool {
	lower := normalizeArtifactClaimText(content)
	if responseDeniesPersistentMemoryMutation(lower) {
		return false
	}
	claimMarkers := []string{
		"recorded your feedback",
		"recorded that feedback",
		"recorded this feedback",
		"saved your feedback",
		"stored your feedback",
		"persisted your feedback",
		"added this to memory",
		"added that to memory",
		"saved this to memory",
		"saved that to memory",
		"stored this in memory",
		"stored that in memory",
		"persisted this in memory",
		"persisted that in memory",
		"i will remember that",
		"i'll remember that",
		"i have remembered",
		"i've remembered",
		"i have recorded your",
		"i've recorded your",
		"i have recorded this",
		"i've recorded this",
		"i have recorded that",
		"i've recorded that",
		"i have saved your",
		"i've saved your",
		"i have saved this",
		"i've saved this",
		"i have saved that",
		"i've saved that",
		"i have stored your",
		"i've stored your",
		"i have stored this",
		"i've stored this",
		"i have stored that",
		"i've stored that",
	}
	return containsAnyMarker(lower, claimMarkers)
}

func responseDeniesPersistentMemoryMutation(lower string) bool {
	denialMarkers := []string{
		"not recorded",
		"not saved",
		"not stored",
		"not persisted",
		"was not recorded",
		"was not saved",
		"was not stored",
		"was not persisted",
		"could not record",
		"couldn't record",
		"could not save",
		"couldn't save",
		"could not store",
		"couldn't store",
		"unable to record",
		"unable to save",
		"unable to store",
		"no memory was created",
		"no policy was ingested",
		"cannot persist",
		"can't persist",
		"do not persist",
	}
	return containsAnyMarker(lower, denialMarkers)
}

func artifactWriteToolAttempted(results []ToolResultEntry) bool {
	for _, tr := range results {
		if agenttools.WritesPersistentArtifact(tr.ToolName) {
			return true
		}
	}
	return false
}

func hasSuccessfulMemoryPersistenceEvidence(results []ToolResultEntry) bool {
	for _, tr := range results {
		switch agenttools.OperationClassForName(tr.ToolName) {
		case agenttools.OperationAuthorityWrite, agenttools.OperationDataWrite:
			if !toolResultSignalsFailure(tr) {
				return true
			}
		default:
			continue
		}
	}
	return false
}

func memoryBackedActionEvidenceRequired(prompt string) bool {
	return looksLikeMemoryBackedActionTask(strings.ToLower(prompt))
}

func memoryBackedActionHasEvidenceOrBlocker(ctx *GuardContext, content string) bool {
	lower := strings.ToLower(content)
	if containsAnyMarker(lower, []string{
		"which project", "which repo", "which file", "what should i focus",
		"need one", "need a target", "need a scope",
	}) {
		return true
	}
	if containsAnyMarker(lower, []string{
		"no memories", "no stored memories", "no relevant memories",
		"memory search returned", "recall_memory returned",
		"policy denied", "permission denied", "access denied", "tool failed", "tool error",
	}) {
		return true
	}
	for _, tr := range ctx.ToolResults {
		name := strings.TrimSpace(strings.ToLower(tr.ToolName))
		if name == "recall_memory" {
			return true
		}
	}
	if memoryArtifactEvidenceAvailable(ctx) && contentMentionsMemoryArtifactEvidence(lower) {
		return true
	}
	return false
}

func memoryArtifactEvidenceAvailable(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	return strings.TrimSpace(ctx.MemoryContext) != "" || strings.TrimSpace(ctx.MemoryIndex) != ""
}

func contentMentionsMemoryArtifactEvidence(lower string) bool {
	return containsAnyMarker(lower, []string{
		"available memory",
		"found an entry",
		"found entries",
		"found references",
		"memory index",
		"memory indices",
		"memory suggests",
		"retrieved evidence",
		"reviewing my memories",
		"stored memory",
		"working memory",
	})
}

func hasSuccessfulArtifactWriteEvidence(results []ToolResultEntry) bool {
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) {
			continue
		}
		if toolResultSignalsFailure(tr) {
			continue
		}
		if tr.ArtifactProof != nil {
			return true
		}
		if proof, ok := agenttools.ParseArtifactProof(tr.Metadata); ok && proof != nil {
			return true
		}
	}
	return false
}

func hasSuccessfulArtifactWriteEvidenceUnderRoot(results []ToolResultEntry, root string) bool {
	root = strings.TrimSpace(root)
	if root == "" {
		return hasSuccessfulArtifactWriteEvidence(results)
	}
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) {
			continue
		}
		if toolResultSignalsFailure(tr) || tr.ArtifactProof == nil {
			continue
		}
		resolved := strings.TrimSpace(tr.ArtifactProof.ResolvedPath)
		if resolved == "" {
			continue
		}
		if pathWithin(filepath.Clean(resolved), filepath.Clean(root)) {
			return true
		}
	}
	return false
}

func hasSuccessfulArtifactWriteEvidenceForExpectedPath(results []ToolResultEntry, prompt string) bool {
	expected := ParseExpectedArtifactSpecs(prompt)
	expectedPaths := make([]string, 0, len(expected))
	for _, spec := range expected {
		expectedPaths = append(expectedPaths, spec.Path)
	}
	if len(expectedPaths) == 0 {
		for _, match := range artifactPathMentionRE.FindAllStringSubmatch(prompt, -1) {
			if len(match) > 1 {
				expectedPaths = append(expectedPaths, match[1])
			}
		}
	}
	if len(expectedPaths) == 0 {
		return false
	}
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) || toolResultSignalsFailure(tr) || tr.ArtifactProof == nil {
			continue
		}
		proofPath := filepath.Clean(strings.TrimSpace(tr.ArtifactProof.Path))
		if proofPath == "." || proofPath == "" {
			continue
		}
		for _, expectedPath := range expectedPaths {
			specPath := filepath.Clean(strings.TrimSpace(expectedPath))
			if specPath == "." || specPath == "" {
				continue
			}
			if strings.EqualFold(proofPath, specPath) {
				return true
			}
		}
	}
	return false
}

func artifactWriteEvidenceOrBlockerRequired(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	if !persistentArtifactProofRequired(ctx.UserPrompt) && strings.TrimSpace(ctx.DestinationRoot) == "" {
		return false
	}
	for _, name := range ctx.SelectedToolNames {
		if agenttools.WritesPersistentArtifact(name) {
			return true
		}
	}
	return artifactWriteToolAttempted(ctx.ToolResults)
}

func artifactWriteToolObservedConcreteBlocker(results []ToolResultEntry) bool {
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) {
			continue
		}
		if artifactWriteFailureIsRetryableModelArgument(tr.Output) {
			continue
		}
		if toolResultSignalsFailure(tr) || toolResultSignalsPolicyOrSandboxDenial(tr) {
			return true
		}
	}
	return false
}

func artifactWriteFailureIsRetryableModelArgument(output string) bool {
	lower := strings.ToLower(strings.TrimSpace(output))
	return strings.Contains(lower, "path is required") ||
		strings.Contains(lower, "content is required") ||
		strings.Contains(lower, "invalid params")
}

func webSourcedArtifactEvidenceRequired(ctx *GuardContext) bool {
	if ctx == nil || !looksLikeArtifactWriteTurn(ctx.UserPrompt) {
		return false
	}
	lower := strings.ToLower(ctx.UserPrompt)
	if len(ExpectedSourceURLs(ctx.UserPrompt)) > 0 &&
		containsAnyMarker(lower, []string{"web", "browser", "source-read", "source read", "inspect", "fetch", "http"}) {
		return true
	}
	return containsAnyMarker(lower, []string{
		"web/browser/source-read",
		"source-read tool",
		"browser/source-read",
	})
}

func liveWebReadValueGroundingRequired(ctx *GuardContext) bool {
	if ctx == nil || requestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	if webReadEvidenceGroundingEnforcementSkipped(ctx) {
		return false
	}
	if ctx.HasIntent("current_events") {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt))
	if lower == "" {
		return false
	}
	if len(ExpectedSourceURLs(ctx.UserPrompt)) > 0 || len(ExpectedSourceURLs(ctx.OriginalUserPrompt)) > 0 {
		return true
	}
	explicitWebReadMarkers := []string{
		"use a browser", "browser tool", "open http", "fetch http",
		"web-read", "source-read", "report the observed", "observed page",
		"page title", "verify whether web access works",
	}
	if containsAnyMarker(lower, explicitWebReadMarkers) {
		return true
	}
	liveMarkers := []string{
		"right now", "today", "latest", "live",
		"weather", "forecast", "temperature", "rain", "snow", "storm", "thunderstorm",
		"flight", "airport", "departures", "arrivals", "delay", "delays", "cancellations", "disruptions",
		"price", "score", "news", "status",
	}
	return containsAnyMarker(lower, liveMarkers)
}

func webReadEvidenceGroundingEnforcementSkipped(ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt))
	return strings.Contains(lower, "current-turn continuation context") ||
		strings.Contains(lower, "user follow-up is a state-based continuation") ||
		strings.Contains(lower, "user follow-up is a pending-action continuation") ||
		strings.Contains(lower, "execute the resolved pending action") ||
		strings.Contains(lower, "resolved pending action:") ||
		strings.Contains(lower, "continue from that exact pending action") ||
		strings.Contains(lower, "continue the exact pending action")
}

// webReadEvidenceLacksUsableContent reports whether a web-read tool output
// carries no readable content to ground an answer on — an empty body, a result
// that is only HTTP transport status (URL/status/header lines), or a Wikipedia
// REST "no-extract" payload (the fetched page has no prose body). Such a fetch
// completed at the transport layer but yields nothing to synthesize from, so it
// must not count as successful web-read evidence or contribute grounding
// markers; otherwise the agent can "ground" an answer by merely echoing the
// empty source's URL.
func webReadEvidenceLacksUsableContent(output string) bool {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return true
	}
	if agenttools.WebReadOutputHasOnlyTransportStatus(trimmed) {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, `"type":"no-extract"`) ||
		strings.Contains(lower, `"type": "no-extract"`)
}

func hasSuccessfulWebSourceReadEvidence(results []ToolResultEntry) bool {
	for _, tr := range results {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead {
			continue
		}
		if toolResultSignalsFailure(tr) {
			continue
		}
		if !webReadEvidenceLacksUsableContent(tr.Output) {
			return true
		}
	}
	return false
}

func successfulWebReadEvidenceMarkers(results []ToolResultEntry) []string {
	var markers []string
	for _, tr := range results {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead ||
			toolResultSignalsFailure(tr) {
			continue
		}
		output := strings.TrimSpace(tr.Output)
		if output == "" || webReadEvidenceLacksUsableContent(output) {
			continue
		}
		for _, line := range strings.Split(output, "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "page url", "url", "source url":
				markers = appendWebEvidenceURLMarkers(markers, value)
			case "page title", "title":
				markers = appendMeaningfulMarker(markers, value)
			}
		}
		for _, rawURL := range webEvidenceURLRE.FindAllString(output, -1) {
			markers = appendWebEvidenceURLMarkers(markers, rawURL)
		}
	}
	return uniqueMeaningfulMarkers(markers)
}

func successfulWebReadEvidenceGroundingMarkers(ctx *GuardContext) []string {
	if ctx == nil {
		return nil
	}
	markers := successfulWebReadEvidenceValueMarkers(ctx.ToolResults)
	if len(markers) > 0 {
		return markers
	}
	markers = successfulWebReadEvidenceContextMarkers(ctx.ToolResults)
	if len(markers) > 0 {
		return markers
	}
	if currentInfoWebReadValueGroundingRequired(ctx) {
		return nil
	}
	return successfulWebReadEvidenceMarkers(ctx.ToolResults)
}

func currentInfoWebReadValueGroundingRequired(ctx *GuardContext) bool {
	if ctx == nil || requestedActionClass(ctx) != agenttools.OperationWebRead {
		return false
	}
	if ctx.HasIntent("current_events") {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(ctx.UserPrompt + "\n" + ctx.OriginalUserPrompt))
	if lower == "" {
		return false
	}
	liveMarkers := []string{
		"right now", "today", "latest", "live",
		"weather", "forecast", "temperature", "rain", "snow", "storm", "thunderstorm",
		"flight", "airport", "departures", "arrivals", "delay", "delays", "cancellations", "disruptions",
		"route", "trip", "traffic", "road conditions", "price", "score", "news", "status",
	}
	return containsAnyMarker(lower, liveMarkers)
}

func successfulWebReadEvidenceValueMarkers(results []ToolResultEntry) []string {
	var markers []string
	for _, tr := range results {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead ||
			toolResultSignalsFailure(tr) {
			continue
		}
		if webReadEvidenceLacksUsableContent(tr.Output) {
			continue
		}
		summary := firstWebEvidenceSummaryLine(tr.Output)
		if summary == "" {
			continue
		}
		markers = appendMeaningfulMarker(markers, summary)
		for _, token := range strings.Fields(summary) {
			markers = appendMeaningfulMarker(markers, strings.Trim(token, " \t,.;:()[]{}"))
		}
		markers = appendStructuredScalarEvidenceMarkers(markers, tr.Output)
	}
	return uniqueMeaningfulMarkers(markers)
}

func appendStructuredScalarEvidenceMarkers(markers []string, output string) []string {
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimLeft(line, "-*# \t,")), ":")
		if !ok {
			continue
		}
		key = strings.Trim(key, " \t`'\"")
		value = strings.Trim(value, " \t`'\",")
		if key == "" || value == "" || !webEvidenceScalarKeyUseful(key) {
			continue
		}
		markers = appendEvidencePhraseMarkers(markers, key)
		markers = appendEvidencePhraseMarkers(markers, value)
	}
	return markers
}

func webEvidenceScalarKeyUseful(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "observation_time", "time", "temp_c", "temp_f", "temperature", "weatherdesc", "humidity",
		"visibility", "windspeedkmph", "winddir16point", "precipmm", "uvindex", "date":
		return true
	default:
		return false
	}
}

func successfulWebReadEvidenceContextMarkers(results []ToolResultEntry) []string {
	var markers []string
	for _, tr := range results {
		if agenttools.OperationClassForName(tr.ToolName) != agenttools.OperationWebRead ||
			toolResultSignalsFailure(tr) {
			continue
		}
		output := strings.TrimSpace(tr.Output)
		if output == "" {
			continue
		}
		for _, line := range strings.Split(output, "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimLeft(line, "-*# \t")), ":")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "page title", "title":
				markers = appendEvidencePhraseMarkers(markers, value)
			case "page url", "url", "source url":
				markers = appendURLPhraseMarkers(markers, value)
			}
		}
		for _, rawURL := range webEvidenceURLRE.FindAllString(output, -1) {
			markers = appendURLPhraseMarkers(markers, rawURL)
		}
	}
	return uniqueMeaningfulMarkers(markers)
}

func appendWebEvidenceURLMarkers(markers []string, raw string) []string {
	raw = strings.Trim(strings.TrimSpace(raw), ".,;")
	if raw == "" {
		return markers
	}
	markers = appendMeaningfulMarker(markers, raw)
	markers = appendMeaningfulMarker(markers, strings.TrimRight(raw, "/"))
	if host := hostFromHTTPURL(raw); host != "" {
		markers = appendMeaningfulMarker(markers, host)
		markers = appendMeaningfulMarker(markers, strings.TrimPrefix(host, "www."))
	}
	return markers
}

func appendURLPhraseMarkers(markers []string, raw string) []string {
	raw = strings.Trim(strings.TrimSpace(raw), ".,;")
	if raw == "" {
		return markers
	}
	parsed, err := url.Parse(raw)
	if err == nil {
		markers = appendEvidencePhraseMarkers(markers, parsed.Path)
		markers = appendEvidencePhraseMarkers(markers, parsed.RawQuery)
	}
	decoded, err := url.QueryUnescape(raw)
	if err == nil {
		markers = appendEvidencePhraseMarkers(markers, decoded)
	}
	return markers
}

func appendEvidencePhraseMarkers(markers []string, text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return markers
	}
	replacer := strings.NewReplacer(
		"Google Maps", " ",
		"https", " ",
		"http", " ",
		"www", " ",
		"com", " ",
		"maps", " ",
		"google", " ",
		"dir", " ",
		"data", " ",
		"api", " ",
		"query", " ",
		"entry", " ",
		"travelmode", " ",
	)
	normalized := replacer.Replace(text)
	fields := strings.FieldsFunc(normalized, func(r rune) bool {
		return (r < 'A' || r > 'Z') &&
			(r < 'a' || r > 'z') &&
			(r < '0' || r > '9') &&
			r != '\'' &&
			r != '-'
	})
	for _, field := range fields {
		field = strings.Trim(field, " \t,.;:()[]{}'\"")
		if len(field) < 4 || evidenceContextStopWord(field) {
			continue
		}
		markers = appendMeaningfulMarker(markers, field)
	}
	return markers
}

func evidenceContextStopWord(token string) bool {
	switch strings.ToLower(strings.TrimSpace(token)) {
	case "route", "routepreview", "search", "place", "direction", "directions", "destination", "origin",
		"maps", "google", "travelmode", "driving", "walking", "bicycling", "transit", "unknown",
		"from", "nach", "with", "without", "this", "that", "today", "trip":
		return true
	default:
		return false
	}
}

func hostFromHTTPURL(raw string) string {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	host := strings.SplitN(trimmed, "/", 2)[0]
	host = strings.TrimSpace(host)
	if host == "" || strings.Contains(host, " ") {
		return ""
	}
	return host
}

func appendMeaningfulMarker(markers []string, marker string) []string {
	marker = strings.TrimSpace(marker)
	if len(marker) < 4 {
		return markers
	}
	return append(markers, marker)
}

func uniqueMeaningfulMarkers(markers []string) []string {
	seen := map[string]bool{}
	var unique []string
	for _, marker := range markers {
		key := strings.ToLower(strings.TrimSpace(marker))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, marker)
	}
	return unique
}

func contentMentionsAnyMarker(content string, markers []string) bool {
	lower := strings.ToLower(content)
	for _, marker := range markers {
		if strings.Contains(lower, strings.ToLower(marker)) {
			return true
		}
	}
	return false
}

func missingArtifactWriteContentPhrases(results []ToolResultEntry, prompt string) []string {
	phrases := ExpectedArtifactContentPhrases(prompt)
	if len(phrases) == 0 {
		return nil
	}
	var writtenContent []string
	for _, tr := range results {
		if !agenttools.WritesPersistentArtifact(tr.ToolName) || toolResultSignalsFailure(tr) || tr.ArtifactProof == nil {
			continue
		}
		content := strings.TrimSpace(tr.ArtifactProof.Content)
		if content == "" {
			content = strings.TrimSpace(tr.ArtifactProof.ContentPreview)
		}
		if content != "" {
			writtenContent = append(writtenContent, content)
		}
	}
	if len(writtenContent) == 0 {
		return nil
	}
	joined := strings.ToLower(strings.Join(writtenContent, "\n"))
	var missing []string
	for _, phrase := range phrases {
		if !strings.Contains(joined, strings.ToLower(phrase)) {
			missing = append(missing, phrase)
		}
	}
	return missing
}

func inspectionListingCoverageRequired(prompt string) bool {
	lower := strings.ToLower(prompt)
	if inspectionAggregatePrompt(lower) && !inspectionEntryListingPrompt(lower) {
		return false
	}
	actionMarkers := []string{"list", "report", "summarize", "summary", "top-level", "entries", "contents", "what is there", "what's there"}
	targetMarkers := []string{"directory", "folder", "path", "vault", "files", "filenames", "filename", "file names", "entries", "contents"}
	return containsAnyMarker(lower, actionMarkers) && containsAnyMarker(lower, targetMarkers)
}

func inspectionAggregatePrompt(lowerPrompt string) bool {
	return containsAnyMarker(lowerPrompt, []string{
		"count", "how many", "number of", "total", "aggregate",
	})
}

func inspectionEntryListingPrompt(lowerPrompt string) bool {
	return containsAnyMarker(lowerPrompt, []string{
		"list", "entries", "contents", "names", "filenames", "file names",
		"filename", "top-level", "top level", "show me", "what is there", "what's there",
	})
}

func inspectionEvidenceEntries(results []ToolResultEntry) []string {
	entries := make([]string, 0, 8)
	for _, tr := range results {
		if !inspectionToolProvidesListing(tr.ToolName) || toolResultSignalsFailure(tr) {
			continue
		}
		for _, line := range strings.Split(tr.Output, "\n") {
			entry := normalizeInspectionEntry(line)
			if entry == "" {
				continue
			}
			entries = append(entries, entry)
			if len(entries) >= 12 {
				return entries
			}
		}
	}
	return entries
}

func inspectionToolProvidesListing(toolName string) bool {
	name := strings.ToLower(toolName)
	return strings.Contains(name, "glob") ||
		strings.Contains(name, "list") ||
		strings.Contains(name, "search") ||
		strings.Contains(name, "inventory") ||
		strings.Contains(name, "inspect")
}

func normalizeInspectionEntry(line string) string {
	entry := strings.TrimSpace(line)
	entry = strings.TrimPrefix(entry, "- ")
	entry = strings.TrimPrefix(entry, "* ")
	entry = strings.Trim(entry, "`'\" ")
	entry = stripInspectionEntryAdornment(entry)
	if entry == "" || strings.HasPrefix(entry, "{") || strings.HasPrefix(entry, "[") {
		return ""
	}
	lower := strings.ToLower(entry)
	if strings.HasPrefix(lower, "matched ") && strings.Contains(lower, " showing first ") {
		return ""
	}
	entry = strings.TrimRight(entry, "/")
	base := filepath.Base(entry)
	if base == "." || base == string(filepath.Separator) {
		return ""
	}
	return base
}

var inspectionEntryAdornmentRE = regexp.MustCompile(`\s+\((?:\d+(?:\.\d+)?\s*)?(?:bytes?|kb|mb|gb|items?|entries?)\)\s*$`)

func stripInspectionEntryAdornment(entry string) string {
	return strings.TrimSpace(inspectionEntryAdornmentRE.ReplaceAllString(entry, ""))
}

func contentMentionsObservedInspectionEntry(content string, entries []string) bool {
	lower := strings.ToLower(content)
	for _, entry := range entries {
		if len(entry) < 3 {
			continue
		}
		if strings.Contains(lower, strings.ToLower(entry)) {
			return true
		}
	}
	return false
}

// --- PersonalityIntegrityGuard ---

// PersonalityIntegrityGuard strips foreign AI identity boilerplate from
// responses (e.g., "As an AI developed by OpenAI" or "I am Claude").
type PersonalityIntegrityGuard struct{}

var foreignIdentityMarkers = []string{
	"as an ai developed by",
	"as an ai language model",
	"i am claude",
	"i'm chatgpt",
	"as a large language model",
	"i was created by openai",
	"i was created by anthropic",
	"i was made by google",
	"as an ai developed by microsoft",
	"as an ai text-based interface",
	"as an ai, i can't",
	"as an ai, i cannot",
	"as a language model",
}

func (g *PersonalityIntegrityGuard) Name() string { return "personality_integrity" }
func (g *PersonalityIntegrityGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)
	for _, marker := range foreignIdentityMarkers {
		if strings.Contains(lower, marker) {
			cleaned := stripSentencesContaining(content, foreignIdentityMarkers)
			if strings.TrimSpace(cleaned) == "" {
				return GuardResult{
					Passed: false, Retry: true,
					Reason: "response consisted entirely of foreign identity boilerplate",
				}
			}
			return GuardResult{Passed: false, Content: cleaned}
		}
	}
	return GuardResult{Passed: true}
}
func (g *PersonalityIntegrityGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	return g.Check(content)
}

// --- ExecutionBlockGuard (LS-002) ---

// ExecutionBlockGuard detects false "I did not execute" messages where the
// agent claims it didn't run a tool when it should have. Matches Rust's
// execution truth guard for the specific "false negative" case.
type ExecutionBlockGuard struct{}

var execBlockPatterns = []string{
	"i did not execute a tool",
	"i did not execute a delegated subagent task",
	"i did not execute a cron scheduling tool",
}

func (g *ExecutionBlockGuard) Name() string { return "execution_block" }
func (g *ExecutionBlockGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)
	for _, m := range execBlockPatterns {
		if strings.Contains(lower, m) {
			cleaned := stripSentencesContaining(content, execBlockPatterns)
			if strings.TrimSpace(cleaned) == "" {
				return GuardResult{
					Passed: false, Retry: true,
					Reason: "response consisted entirely of false execution block claims",
				}
			}
			return GuardResult{Passed: false, Content: cleaned}
		}
	}
	return GuardResult{Passed: true}
}
func (g *ExecutionBlockGuard) CheckWithContext(content string, _ *GuardContext) GuardResult {
	return g.Check(content)
}

// --- DelegationMetadataGuard (LS-004) ---

// DelegationMetadataGuard strips internal delegation/orchestration metadata
// that should never be visible to the user. Matches Rust's
// strip_internal_delegation_metadata sanitizer.
type DelegationMetadataGuard struct{}

var delegationMetadataPatterns = []string{
	"delegated_subagent=",
	"selected_subagent=",
	"subtask 1 ->",
	"subtask 2 ->",
	"subtask 3 ->",
	"expected_utility_margin",
	"decomposition gate decision",
}

func (g *DelegationMetadataGuard) Name() string { return "delegation_metadata" }
func (g *DelegationMetadataGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)
	for _, m := range delegationMetadataPatterns {
		if strings.Contains(lower, m) {
			cleaned := stripSentencesContaining(content, delegationMetadataPatterns)
			if strings.TrimSpace(cleaned) == "" {
				return GuardResult{
					Passed: false, Retry: true,
					Reason: "response consisted entirely of internal delegation metadata",
				}
			}
			return GuardResult{Passed: false, Content: cleaned}
		}
	}
	return GuardResult{Passed: true}
}
func (g *DelegationMetadataGuard) CheckWithContext(content string, _ *GuardContext) GuardResult {
	return g.Check(content)
}

// --- FilesystemDenialGuard (LS-005) ---

// FilesystemDenialGuard detects false filesystem-access denials where the agent
// claims it cannot access files when it has tool access. Matches Rust's
// intent classifier + execution shortcut for filesystem prompts.
type FilesystemDenialGuard struct{}

var filesystemDenialPatterns = []string{
	"can't access your files",
	"cannot access your files",
	"can't access your folders",
	"cannot access your folders",
	"don't have access to your files",
	"as an ai, i don't have access to your files",
	"as an ai text-based interface, i'm not able to directly access",
	"need the path added to the allowed list",
	"need this path added to the allowed list",
	"need it added to the allowed list",
	"path added to the allowed list before i can",
	"need the path added to allowed_paths",
	"must be added to allowed_paths",
	"needs to be added to allowed_paths",
}

func (g *FilesystemDenialGuard) Name() string { return "filesystem_denial" }
func (g *FilesystemDenialGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)
	for _, m := range filesystemDenialPatterns {
		if strings.Contains(lower, m) {
			cleaned := stripSentencesContaining(content, filesystemDenialPatterns)
			if strings.TrimSpace(cleaned) == "" {
				return GuardResult{
					Passed: false, Retry: true,
					Reason: "response consisted entirely of false filesystem-access denial",
				}
			}
			return GuardResult{Passed: false, Content: cleaned}
		}
	}
	return GuardResult{Passed: true}
}

func (g *FilesystemDenialGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx != nil {
		for _, tr := range ctx.ToolResults {
			if toolResultSignalsPolicyOrSandboxDenial(tr) {
				return GuardResult{Passed: true}
			}
		}
	}
	return g.Check(content)
}

// --- LiteraryQuoteRetryGuard (Wave 8, #77) ---

// LiteraryQuoteRetryGuard detects when the model narrates literary quotes,
// song lyrics, or extended passages instead of providing original content.
// These are often hallucinated or improperly attributed.
type LiteraryQuoteRetryGuard struct{}

var literaryQuoteMarkers = []string{
	"as the poet wrote",
	"in the words of",
	"to quote",
	"as shakespeare said",
	"the famous quote",
	"the poem goes",
	"the verse reads",
	"once upon a midnight dreary",
	"shall i compare thee",
	"it was the best of times",
	"all that glitters",
	"to be or not to be",
	"roses are red",
}

func (g *LiteraryQuoteRetryGuard) Name() string { return "literary_quote_retry" }
func (g *LiteraryQuoteRetryGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)

	// Count quotation mark pairs as indicator of extended quoting.
	quoteCount := strings.Count(content, "\"") / 2
	if quoteCount >= 3 {
		// Check if the content is mostly quotes.
		totalLen := len(content)
		quotedLen := 0
		inQuote := false
		for _, ch := range content {
			if ch == '"' {
				inQuote = !inQuote
				continue
			}
			if inQuote {
				quotedLen++
			}
		}
		if totalLen > 0 && float64(quotedLen)/float64(totalLen) > 0.5 {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response is predominantly quoted material",
				Verdict: GuardRetryRequested,
			}
		}
	}

	for _, marker := range literaryQuoteMarkers {
		if strings.Contains(lower, marker) {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "narrated literary quote detected: " + marker,
				Verdict: GuardRetryRequested,
			}
		}
	}
	return GuardResult{Passed: true}
}
func (g *LiteraryQuoteRetryGuard) CheckWithContext(content string, _ *GuardContext) GuardResult {
	result := g.Check(content)
	if !result.Passed {
		return result
	}

	// Rust-aligned: detect overbroad refusals to provide literary content.
	lower := strings.ToLower(content)
	overbroadRefusalMarkers := []string{
		"i cannot provide quotes related to",
		"sensitive geopolitical situations",
		"helpful and harmless",
		"avoiding engagement with potentially harmful",
	}
	for _, m := range overbroadRefusalMarkers {
		if strings.Contains(lower, m) {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "overbroad refusal to provide literary content: " + m,
				Verdict: GuardRetryRequested,
			}
		}
	}
	return GuardResult{Passed: true}
}

// --- Shared utilities ---

// truncate shortens a string to maxLen, appending "..." if truncated.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// stripSentencesContaining removes sentences that contain any of the markers.
func stripSentencesContaining(text string, markers []string) string {
	sentences := strings.Split(text, ". ")
	var kept []string
	for _, s := range sentences {
		lower := strings.ToLower(s)
		hasMarker := false
		for _, m := range markers {
			if strings.Contains(lower, m) {
				hasMarker = true
				break
			}
		}
		if !hasMarker {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, ". ")
}
