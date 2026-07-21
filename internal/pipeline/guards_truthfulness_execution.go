// Code organization: part of package pipeline, split from guards_truthfulness.go (~500-line cap).
package pipeline

import (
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
		checkWebReadEvidenceGrounding,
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
			Reason: "semantic FALSE_COMPLETION detected: claimed action without tool evidence",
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

// checkWebReadEvidenceGrounding preserves ONE anti-fabrication recovery trigger: when the model
// reports a BLANKET web-read failure ("all tools failed" / "could not retrieve") while the turn holds
// successful web-read value evidence, flag the contradiction so the deterministic evidence-recovery
// replaces the false failure claim with the observed values. The prior literal-marker "evidence not
// used in final answer" branch was CULLED (2026-07-13, swarm design): it false-positived and destroyed
// correct concise grounded answers (recorded: a 309-char example-target.test answer overwritten with the navigate
// echo). Grounding is now shaped at generation via the web-read continuation instruction, not policed
// after the fact. This branch never destroys a correct answer — it only overrides a self-contradicting
// failure claim with the evidence the turn already gathered.
func checkWebReadEvidenceGrounding(content string, ctx *GuardContext) (GuardResult, bool) {
	if requestedActionClass(ctx) != agenttools.OperationWebRead || !hasSuccessfulWebSourceReadEvidence(ctx.ToolResults) {
		return GuardResult{}, false
	}
	if webReadEvidenceGroundingEnforcementSkipped(ctx) {
		return GuardResult{}, false
	}
	if !currentInfoWebReadValueGroundingRequired(ctx) {
		return GuardResult{}, false
	}
	valueMarkers := successfulWebReadEvidenceValueMarkers(ctx.ToolResults)
	if len(valueMarkers) == 0 || !responseReportsBlanketWebReadFailure(content) {
		return GuardResult{}, false
	}
	// SAFETY GATE (closes the partial-failure false-positive): never override an answer that
	// actually USES the gathered evidence. A grounded answer that cites observed values while
	// noting one source failed ("Guardian leads with X; the BBC feed could not be retrieved") is
	// honest, not a blanket-failure lie. Fire ONLY when the answer reports failure AND surfaces
	// none of the gathered evidence values — a true contradiction worth recovering from. This is a
	// negative gate: it can only make the branch fire LESS, so it cannot destroy a grounded answer.
	if answerSurfacesAnyEvidenceValue(content, valueMarkers) {
		return GuardResult{}, false
	}
	return GuardResult{
		Passed: false,
		Retry:  true,
		Reason: "blanket web-read failure contradicted successful web-read evidence",
	}, true
}

// answerSurfacesAnyEvidenceValue reports whether the final answer quotes any of the observed
// web-read evidence value markers — i.e. the answer is grounded in the gathered evidence.
func answerSurfacesAnyEvidenceValue(content string, valueMarkers []string) bool {
	lower := strings.ToLower(content)
	for _, m := range valueMarkers {
		if m = strings.ToLower(strings.TrimSpace(m)); m != "" && strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func responseReportsBlanketWebReadFailure(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	// Failure-claim detection: a grounded answer states the evidence; only an answer that
	// asserts it FAILED/returned-nothing (while the turn holds successful value evidence)
	// contradicts the evidence and must be recovered. These are literal phrasings; the
	// [[kill-exact-match]] roadmap replaces this with a semantic contradiction classifier.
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
		"no current weather info",
		"i wasn't able to pull up the live weather",
		"i was not able to pull up the live weather",
		"i wasn't able to retrieve current weather",
		"i was not able to retrieve current weather",
		"i couldn't retrieve current weather",
		"i could not retrieve current weather",
		"did not return usable",
		"could not be retrieved",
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
