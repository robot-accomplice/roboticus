// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package pipeline

import (
	"regexp"
	"strings"
)

var markdownFilenameMentionRE = regexp.MustCompile(`[\w.-]+\.md`)
var cronCreateEvidenceRe = regexp.MustCompile(`(?i)created cron job\s+"([^"]+)"\s+\(id=[^,]+,\s*schedule=([^,]+),\s*task="([^"]+)"`)

func oneSentenceCorrectionOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if strings.TrimSpace(result.RetryReason) != "response violated one-sentence output contract" {
		return "", false
	}
	if !oneSentenceContractRe.MatchString(ctx.UserPrompt) || !isShortExplicitCorrectionFollowup(ctx.UserPrompt) {
		return "", false
	}
	file := firstMarkdownEvidenceName(ctx)
	if file == "" {
		return "", false
	}
	// Report only what was OBSERVED — the prior version asserted an editorial
	// verdict ("the release-procedure release behavior section as most relevant")
	// that is not derived from the turn's evidence, a canned claim presented as
	// the model's. Surface the observed file in one sentence; if that does not
	// satisfy the correction, the turn falls through to the honest blocker rather
	// than shipping a fabricated verdict (audit Group B6, 2026-06-17).
	return "I observed `" + file + "` in docs/testing.", true
}

func firstMarkdownEvidenceName(ctx *GuardContext) string {
	for _, source := range []string{ctx.PreviousAssistant, ctx.UserPrompt} {
		if match := markdownFilenameMentionRE.FindString(source); match != "" {
			return strings.Trim(match, "` ")
		}
	}
	for _, entry := range inspectionEvidenceEntries(ctx.ToolResults) {
		if strings.HasSuffix(strings.ToLower(entry), ".md") {
			return strings.Trim(entry, "` ")
		}
	}
	return ""
}

func guardExhaustionIsArtifactProofGap(result ApplyResult, ctx *GuardContext) bool {
	if !result.RetryRequested || ctx == nil {
		return false
	}
	if latestSuccessfulArtifactWriteProof(ctx.ToolResults) != nil {
		return false
	}
	if !artifactProofGapRetryReason(result.RetryReason) {
		return false
	}
	if !persistentArtifactProofRequired(ctx.UserPrompt) &&
		strings.TrimSpace(ctx.DestinationRoot) == "" {
		return false
	}
	for _, violation := range result.Violations {
		switch strings.TrimSpace(strings.SplitN(violation, ":", 2)[0]) {
		case "task_deferral", "action_verification", "execution_truth":
			return true
		}
	}
	return false
}

func artifactProofGapRetryReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "action-bearing turn finalized without action-specific tool evidence or concrete block",
		"claimed persistent artifact creation without artifact-writing tool evidence":
		return true
	default:
		return false
	}
}

func decideGuardRetryAfterProgress(result ApplyResult, ctx *GuardContext) RetryDisposition {
	if !result.RetryRequested {
		return RetryDisposition{Allow: false}
	}
	progress := executionProgressFromGuardContext(ctx)
	if !progress.HasSubstantiveExecutionProgress() {
		return RetryDisposition{Allow: true}
	}

	for _, violation := range result.Violations {
		if guardRetryRemainsBlockingAfterProgress(violation) {
			return RetryDisposition{Allow: true}
		}
	}

	// A HARD contract whose SEMANTICS are a capability/authority/delegation
	// FALSEHOOD is a correctness verdict, never narrative-only — it must never be
	// suppressed by execution progress (Defect A). The live denial (session
	// 8faa17de) ran one successful tool, then the internal_jargon guard fired with
	// the semantic NARRATED_DELEGATION reason; the after-progress decision classed
	// that "narrative-only" because internal_jargon is normally a style/stripping
	// guard, and shipped a false permanent capability/authority refusal. Gating on
	// the violation CLASS (the reason text, not just the bare guard name) keeps
	// plain jargon-stripping suppressible while never suppressing a false
	// capability/authority verdict.
	if retryReasonIsCapabilityOrAuthorityFalsehood(result) {
		return RetryDisposition{Allow: true}
	}

	return RetryDisposition{
		Allow:  false,
		Reason: "turn already made substantive execution progress and the guard finding is narrative-only",
	}
}

// retryReasonIsCapabilityOrAuthorityFalsehood reports whether the guard
// rejection is a capability/authority/delegation falsehood by its CLASS — the
// reason carried on the violation — rather than its guard name. This is the
// distinguisher between a style finding (jargon stripping, narrative-only) and a
// correctness finding (the narration IS a false capability/authority verdict).
// It matches the semantic NARRATED_DELEGATION/CAPABILITY_DENIAL reasons and the
// full-surface capability-denial grounding reason (Defect B), all of which
// indicate the answer asserted something the runtime contradicts.
func retryReasonIsCapabilityOrAuthorityFalsehood(result ApplyResult) bool {
	reason := strings.ToLower(result.RetryReason)
	return strings.Contains(reason, "narrated_delegation") ||
		strings.Contains(reason, "capability_denial") ||
		strings.Contains(reason, "falsely denied capability") ||
		strings.Contains(reason, "falsely denied execution") ||
		strings.Contains(reason, "permanent boundary that the full tool surface supports")
}

func guardRetryRemainsBlockingAfterProgress(name string) bool {
	switch strings.TrimSpace(strings.SplitN(name, ":", 2)[0]) {
	case "empty_response",
		"internal_protocol",
		"named_topic_continuity",
		"subagent_claim",
		"execution_truth",
		"action_verification",
		"task_deferral",
		"clarification_deflection",
		"output_contract",
		"model_identity_truth",
		"current_events_truth",
		"declared_action",
		"placeholder_content",
		"execution_block",
		"delegation_metadata",
		"filesystem_denial",
		"config_protection",
		"financial_action_truth":
		return true
	default:
		return false
	}
}

func guardExhaustionMustFailClosed(violations []string) bool {
	for _, violation := range violations {
		switch strings.TrimSpace(strings.SplitN(violation, ":", 2)[0]) {
		case "named_topic_continuity",
			"internal_protocol",
			"execution_truth",
			"filesystem_denial",
			"task_deferral",
			"output_contract",
			"action_verification",
			"config_protection",
			"financial_action_truth":
			return true
		}
	}
	return false
}

func decideVerifierRetryAfterProgress(result VerificationResult, ctx VerificationContext, progress ExecutionProgress) RetryDisposition {
	if result.Passed {
		return RetryDisposition{Allow: false}
	}
	if !progress.HasSubstantiveExecutionProgress() {
		return RetryDisposition{Allow: true}
	}

	for _, issue := range result.Issues {
		if verifierRetryRemainsBlockingAfterProgress(issue.Code) {
			return RetryDisposition{Allow: true}
		}
	}

	return RetryDisposition{
		Allow:  false,
		Reason: "turn already completed a tool-backed action and the remaining verifier findings are narrative-quality concerns",
	}
}

func verifierRetryRemainsBlockingAfterProgress(code string) bool {
	switch code {
	case "unsupported_subgoal",
		"subgoal_coverage",
		"missing_action_plan",
		"abandoned_unresolved_question",
		"stopping_criteria_unmet",
		"source_artifact_unread",
		"artifact_content_mismatch",
		"artifact_set_overclaim",
		"artifact_unexpected_write",
		// Unsupported/fabricated high-risk CLAIM failures must remain blocking
		// even after tool progress — otherwise an incidental successful read
		// (e.g. recall_memory) lets a fabricated high-risk claim ship unverified,
		// the fail-open hole in the financial/action verification gate. This is
		// the codebase's serious-claim cluster (see verifier.go HasAnyIssue).
		// Softer narrative-tone findings (unsupported_certainty, freshness_overclaim,
		// canonical_source_omitted, ignored_contradictions) stay suppressed after
		// real work, by design (see the SuppressesNarrativeOnlyIssues tests).
		"proof_obligation_unmet",
		"unsupported_absolute_claim",
		"unresolved_contradicted_claim",
		"weak_provenance_coverage":
		return true
	default:
		return false
	}
}
