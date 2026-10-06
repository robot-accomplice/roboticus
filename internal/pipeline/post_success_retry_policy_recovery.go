// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package pipeline

import (
	"fmt"
	agenttools "kopos/internal/agent/tools"
	"strings"
)

func recoveredOutcomeForVerifierFailure(result VerificationResult, ctx *GuardContext) (string, bool) {
	return recoveredOutcomeForVerifierFailureWithCurrent(result, ctx, "")
}

// recoveredOutcomeForVerifierFailureWithCurrent extends recoveredOutcomeForVerifierFailure
// with the CURRENT (model) answer so the general gathered-evidence fallback can
// be scoped to the TOTOF-collapse case it exists for: a NON-blank degraded answer
// that would otherwise ship over gathered tool evidence. When the model answer is
// blank, the dedicated blank-result synthesizer
// (synthesizePipelineResultFromToolObservations) already owns delivery, so the
// general fallback defers to it rather than firing a second, parallel path.
func recoveredOutcomeForVerifierFailureWithCurrent(result VerificationResult, ctx *GuardContext, current string) (string, bool) {
	if result.Passed || ctx == nil || !verifierFailureHasEvidenceRecoverableIssue(result) {
		return "", false
	}
	if recovered, ok := webReadOutcomeFromEvidence(ctx); ok {
		return augmentOrReplace(current, recovered), true
	}
	if requestedActionClass(ctx) == agenttools.OperationWebRead && selectedSourceReadTools(ctx) != "" {
		if failures := failedSourceReadToolSummaries(ctx); failures != "" {
			return "We couldn't reach the sources needed to answer this: " + failures + ".", true
		}
	}
	// Filesystem inspection evidence the answer failed to carry. Live defect
	// (manual exercise 2026-06-10): a vault-organization turn ran
	// list_directory/read_file successfully, the verifier flagged 0/2 coverage,
	// and bounded retries converged on a content-free closer ("That's the lay
	// of the land…") that shipped anyway — the user had to demand the output
	// twice. A coverage failure with observed filesystem evidence must never
	// ship evidence-free: project the observed listing/file content plainly.
	if verifierFailureHasCoverageIssue(result) {
		if recovered, ok := filesystemInspectionOutcomeFromEvidence(ctx); ok {
			return augmentOrReplace(current, recovered), true
		}
		// TOTOF-collapse fix (tool-output-to-output-fidelity): web-read and
		// filesystem inspection are not the only tool classes a coverage failure
		// can have gathered evidence from. A turn that ran a DB/MCP read (read_query)
		// or any other successful tool and then under-covered it with a NON-blank
		// degraded answer used to decline here — discarding a correct gathered result
		// and shipping the degraded answer. Deliver the gathered tool evidence rather
		// than collapse to it; never discard a correct gathered result. A BLANK model
		// answer is intentionally left to the dedicated blank-result synthesizer
		// (synthesizePipelineResultFromToolObservations), which owns that path.
		if strings.TrimSpace(current) != "" {
			if recovered, ok := gatheredToolEvidenceOutcome(ctx); ok {
				return augmentOrReplace(current, recovered), true
			}
		}
	}
	return "", false
}

// contentIsNonAnswer reports whether a model answer carries no substantive
// cognition to preserve: empty, a pure task deferral, or investigate-later
// meta-prose ("let me examine…"). It is the shared non-answer gate for evidence
// recovery and the scheduler projector (schedulerContentIsNonAnswer delegates here).
func contentIsNonAnswer(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || responseIsPureTaskDeferral(trimmed) {
		return true
	}
	return containsAnyMarker(strings.ToLower(trimmed), investigateLaterMetaProseMarkers)
}

// answerClaimsIncapability reports whether the model answer denies that it could
// perform the requested action ("tools are now disabled, I can't directly read…").
// augmentOrReplace is only reached with SUCCESSFUL projectable evidence in hand, so
// such a claim is a FALSE capability denial the evidence disproves — it must be
// replaced by the evidence, never preserved (else the false denial leaks to the
// user, TestPipeline_Run_HardGuardExhaustionDoesNotReturnFalseCapabilityDenial).
// Scoped to whole-capability denials ("can't read/access/compare", "unable to
// access", "tools are disabled"), not "can't determine <sub-aspect>" asides, so a
// substantive answer that reports findings is still preserved.
func answerClaimsIncapability(current string) bool {
	lower := strings.ToLower(current)
	return containsAny(lower,
		"tools are now disabled", "tools are disabled", "tools are currently disabled",
		"can't directly", "cannot directly",
		"i can't read", "i cannot read", "i can't access", "i cannot access",
		"unable to read", "unable to access", "i'm unable to", "i am unable to",
		"don't have access", "do not have access", "can't compare", "cannot compare")
}

// augmentOrReplace applies the answer-fidelity rule the scheduler projector
// established (issue KOP-12 (#173)): a SUBSTANTIVE model answer is faithful cognition to
// PRESERVE — append the projected evidence as support rather than overwrite it.
// A non-answer (blank, pure deferral, investigate-later meta-prose) or a false
// capability denial (contradicted by the evidence in hand) carries nothing worth
// keeping and is replaced outright. This never discards a correct model answer and
// never drops the evidence, so it cannot regress the filesystem deliver-the-listing
// or read_query TOTOF-collapse fixes. (The no-current callers pass "" — a
// non-answer — so they replace as before.)
func augmentOrReplace(current, projected string) string {
	projected = strings.TrimSpace(projected)
	if projected == "" || contentIsNonAnswer(current) || answerClaimsIncapability(current) {
		return projected
	}
	return strings.TrimSpace(current) + "\n\n" + projected
}

// gatheredToolEvidenceOutcome projects the newest successful, readable tool
// evidence the turn already gathered into a plain user-facing answer. It is the
// general fallback after the web-read and filesystem-inspection projectors: it
// applies to any tool class, so a coverage failure never collapses a correct
// gathered result to nothing. It reuses the same machine-noise filter and
// section bounds as filesystemInspectionOutcomeFromEvidence (newest-first, at
// most maxGatheredEvidenceSections sections, each bounded), and skips evidence
// already handled by the specialized projectors above.
func gatheredToolEvidenceOutcome(ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	const maxGatheredEvidenceSections = 3
	const maxGatheredSectionBytes = 1600
	var sections []string
	for i := len(ctx.ToolResults) - 1; i >= 0 && len(sections) < maxGatheredEvidenceSections; i-- {
		tr := ctx.ToolResults[i]
		if toolResultSignalsFailure(tr) {
			continue
		}
		// Memory-introspection results (recall_memory, get_memory_stats) are model
		// INPUT the answer is synthesized from — internal store contents, recall ids,
		// trust scores, tier stats — not a user-facing observation to deliver.
		// Projecting the raw form ships a redundant echo OVER the model's own synthesis
		// and leaks internal scaffolding (soak RCA continuity_after_blocked_execution:
		// an empty recall false-passed the keyword check; a non-empty recall dump raised
		// system_prompt_leak). Skip them; the model's answer (preserved by
		// augmentOrReplace) stands on its own.
		if agenttools.ToolIsMemoryIntrospection(tr.ToolName) {
			continue
		}
		body := strings.TrimSpace(tr.Output)
		if tr.ReadProof != nil && strings.TrimSpace(tr.ReadProof.Content) != "" {
			body = strings.TrimSpace(tr.ReadProof.Content)
		}
		// Skip machine noise (transport status, browser snapshots, [ref=eN]) — the
		// recovery must never ship raw bytes as the answer (audit Group B5/C).
		if body == "" || agenttools.ToolOutputLacksReadableContent(body) {
			continue
		}
		if len(body) > maxGatheredSectionBytes {
			body = body[:maxGatheredSectionBytes] + "\n…(truncated)"
		}
		label := "Result"
		if name := strings.TrimSpace(tr.ToolName); name != "" {
			label = "`" + name + "` result"
		}
		// Prepend so the final order is oldest→newest (reads like the work).
		sections = append([]string{label + ":\n\n" + body}, sections...)
	}
	if len(sections) == 0 {
		return "", false
	}
	return "Here is what I gathered:\n\n" + strings.Join(sections, "\n\n"), true
}

// verifierFailureHasCoverageIssue restricts the filesystem projection to the
// "answer didn't carry/cover the work" cluster, so artifact-claim mismatches
// and other blocking findings are not hijacked by an incidental file read.
func verifierFailureHasCoverageIssue(result VerificationResult) bool {
	for _, issue := range result.Issues {
		switch issue.Code {
		case "subgoal_coverage", "missing_action_plan", "stopping_criteria_unmet":
			return true
		}
	}
	return false
}

// filesystemInspectionOutcomeFromEvidence projects the newest successful
// filesystem read/listing evidence into a plain user-facing answer (mirrors
// webReadOutcomeFromEvidence: genuine observed values, no internal
// scaffolding). Newest-first, bounded, at most three evidence sections.
func filesystemInspectionOutcomeFromEvidence(ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	const maxSections = 3
	const maxSectionBytes = 1600
	var sections []string
	for i := len(ctx.ToolResults) - 1; i >= 0 && len(sections) < maxSections; i-- {
		tr := ctx.ToolResults[i]
		if toolResultSignalsFailure(tr) {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(tr.ToolName))
		if name != "list_directory" && name != "read_file" {
			continue
		}
		body := strings.TrimSpace(tr.Output)
		if tr.ReadProof != nil && strings.TrimSpace(tr.ReadProof.Content) != "" {
			body = strings.TrimSpace(tr.ReadProof.Content)
		}
		if body == "" || agenttools.ToolOutputLacksReadableContent(body) {
			// Skip machine noise (transport status, browser snapshots, [ref=eN]):
			// this recovery once shipped raw bytes as the answer (audit Group B5).
			continue
		}
		if len(body) > maxSectionBytes {
			body = body[:maxSectionBytes] + "\n…(truncated)"
		}
		label := "Directory listing"
		if name == "read_file" {
			label = "File contents"
		}
		if path := filesystemEvidencePath(tr); path != "" {
			label += " (`" + path + "`)"
		}
		// Prepend so the final order is oldest→newest (reads like the work).
		sections = append([]string{label + ":\n\n" + body}, sections...)
	}
	if len(sections) == 0 {
		return "", false
	}
	return "Here is what I observed:\n\n" + strings.Join(sections, "\n\n"), true
}

func filesystemEvidencePath(tr ToolResultEntry) string {
	if tr.ReadProof != nil && strings.TrimSpace(tr.ReadProof.Path) != "" {
		return strings.TrimSpace(tr.ReadProof.Path)
	}
	if tr.Inspection != nil && strings.TrimSpace(tr.Inspection.Path) != "" {
		return strings.TrimSpace(tr.Inspection.Path)
	}
	return ""
}

func verifierFailureHasEvidenceRecoverableIssue(result VerificationResult) bool {
	for _, issue := range result.Issues {
		if verifierRetryRemainsBlockingAfterProgress(issue.Code) {
			return true
		}
	}
	return false
}

func webReadOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if !guardExhaustionIsInternalProtocolLeak(result) && !strings.Contains(strings.ToLower(result.RetryReason), "web") {
		return "", false
	}
	if !liveWebReadValueGroundingRequired(ctx) {
		return "", false
	}
	return webReadOutcomeFromEvidence(ctx)
}

func projectWebReadResultFromToolEvidence(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if requestedActionClass(ctx) != agenttools.OperationWebRead {
		return "", false
	}
	if !webReadRetryReasonRecoverableFromEvidence(result.RetryReason) {
		return "", false
	}
	return webReadOutcomeFromEvidence(ctx)
}

func webReadRetryReasonRecoverableFromEvidence(reason string) bool {
	lower := strings.ToLower(strings.TrimSpace(reason))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "successful web evidence") ||
		strings.Contains(lower, "observed web evidence") ||
		strings.Contains(lower, "web-read evidence") ||
		strings.Contains(lower, "web evidence")
}

func webReadOutcomeFromEvidence(ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	evidence, ok := latestSuccessfulWebReadEvidence(ctx)
	if !ok {
		return "", false
	}
	// Present a genuine retrieved value plainly — never wrap it in internal
	// "Source evidence" scaffolding. Bare page metadata (title, reachability) is
	// only an answer to a reachability/title request (a current-info value
	// request with no value is skipped upstream) and is reported naturally.
	if evidence.Summary != "" {
		if evidence.URL != "" {
			return FormatWebEvidenceAttribution(evidence.URL, evidence.Summary), true
		}
		return evidence.Summary, true
	}
	if evidence.Title != "" && evidence.URL != "" {
		return fmt.Sprintf("I reached %s, the page title is %q.", evidence.URL, evidence.Title), true
	}
	if evidence.Title != "" {
		return fmt.Sprintf("The page title is %q.", evidence.Title), true
	}
	if evidence.URL != "" {
		return fmt.Sprintf("%s was reachable, but I couldn't pull specific content from it.", evidence.URL), true
	}
	return "I reached a source but couldn't retrieve usable content from it.", true
}
