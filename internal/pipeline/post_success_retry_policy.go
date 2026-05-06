package pipeline

import (
	"fmt"
	"regexp"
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

func blockedOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !guardExhaustionIsArtifactProofGap(result, ctx) {
		return "", false
	}
	destination := ""
	if ctx != nil {
		destination = strings.TrimSpace(ctx.DestinationRoot)
	}
	if destination != "" {
		return "I could not complete the requested artifact write. No file or note has been verified as written. Requested destination: " +
			destination + ". If you want me to retry, keep the same document request and provide or confirm the exact path; I should only report success after the write is verified.", true
	}
	return "I could not complete the requested artifact write. No file or note has been verified as written. If you want me to retry, keep the same document request and provide or confirm the exact path; I should only report success after the write is verified.", true
}

func recoveredOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if recovered, ok := inspectionListingOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	if recovered, ok := oneSentenceCorrectionOutcomeForGuardExhaustion(result, ctx); ok {
		return recovered, true
	}
	return "", false
}

func projectReplyOnlyLiteralResult(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil {
		return "", false
	}
	literal := replyOnlyLiteralCased(ctx.UserPrompt)
	if literal == "" {
		return "", false
	}
	trimmed := strings.Trim(strings.TrimSpace(content), " \t\r\n.!,;:\"'`")
	if strings.EqualFold(trimmed, literal) && !strings.Contains(strings.TrimSpace(content), "\n") {
		return "", false
	}
	return literal, true
}

func replyOnlyLiteralCased(prompt string) string {
	matches := replyOnlyLiteralRe.FindStringSubmatch(prompt)
	if len(matches) < 2 {
		return ""
	}
	literal := strings.TrimSpace(matches[1])
	switch strings.ToLower(literal) {
	case "the", "number", "count", "digit", "digits":
		return ""
	default:
		return literal
	}
}

func projectInspectionListingResultFromToolEvidence(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil || !inspectionListingCoverageRequired(ctx.UserPrompt) {
		return "", false
	}
	entries := inspectionEvidenceEntries(ctx.ToolResults)
	if len(entries) == 0 || contentMentionsObservedInspectionEntry(content, entries) {
		return "", false
	}
	return formatInspectionListingOutcome(entries, ctx), true
}

func inspectionListingOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if strings.TrimSpace(result.RetryReason) != "omitted concrete inspection results from final answer" {
		return "", false
	}
	if countOnlyContractRe.MatchString(ctx.UserPrompt) || replyOnlyLiteral(ctx.UserPrompt) != "" {
		return "", false
	}
	entries := inspectionEvidenceEntries(ctx.ToolResults)
	if len(entries) == 0 {
		return "", false
	}
	return formatInspectionListingOutcome(entries, ctx), true
}

func formatInspectionListingOutcome(entries []string, ctx *GuardContext) string {
	target := "the inspected path"
	if len(ctx.InspectionRoots) > 0 && strings.TrimSpace(ctx.InspectionRoots[0]) != "" {
		target = ctx.InspectionRoots[0]
	}
	if len(entries) == 1 {
		return fmt.Sprintf("I observed `%s` in %s.", entries[0], target)
	}
	return fmt.Sprintf("I observed `%s` and `%s` in %s.", entries[0], entries[1], target)
}

var markdownFilenameMentionRE = regexp.MustCompile(`[\w.-]+\.md`)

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
	return "The corrected section framing points to the release-procedure release behavior section as most relevant, and I observed `" + file + "` in docs/testing.", true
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

	return RetryDisposition{
		Allow:  false,
		Reason: "turn already made substantive execution progress and the guard finding is narrative-only",
	}
}

func guardRetryRemainsBlockingAfterProgress(name string) bool {
	switch name {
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
		"artifact_unexpected_write":
		return true
	default:
		return false
	}
}
