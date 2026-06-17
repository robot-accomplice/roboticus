// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package pipeline

import (
	"fmt"
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

func recoveredOutcomeForVerifierFailure(result VerificationResult, ctx *GuardContext) (string, bool) {
	if result.Passed || ctx == nil || !verifierFailureHasEvidenceRecoverableIssue(result) {
		return "", false
	}
	if recovered, ok := webReadOutcomeFromEvidence(ctx); ok {
		return recovered, true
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
			return recovered, true
		}
	}
	return "", false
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
			label += " — `" + path + "`"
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
		strings.Contains(lower, "falsely denied capability") ||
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
			return fmt.Sprintf("From %s: %s", evidence.URL, evidence.Summary), true
		}
		return evidence.Summary, true
	}
	if evidence.Title != "" && evidence.URL != "" {
		return fmt.Sprintf("I reached %s — the page title is %q.", evidence.URL, evidence.Title), true
	}
	if evidence.Title != "" {
		return fmt.Sprintf("The page title is %q.", evidence.Title), true
	}
	if evidence.URL != "" {
		return fmt.Sprintf("%s was reachable, but I couldn't pull specific content from it.", evidence.URL), true
	}
	return "I reached a source but couldn't retrieve usable content from it.", true
}
