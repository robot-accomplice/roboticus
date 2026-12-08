// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package retrypolicy

import (
	"fmt"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/turntext"
	"strings"
)

// contentIsNonAnswer reports whether a model answer carries no substantive
// cognition to preserve: empty, a pure task deferral, or investigate-later
// meta-prose ("let me examine…"). It is the non-answer gate for evidence recovery.
func contentIsNonAnswer(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || responseIsPureTaskDeferral(trimmed) {
		return true
	}
	return turntext.ContainsAnyMarker(strings.ToLower(trimmed), investigateLaterMetaProseMarkers)
}

// investigateLaterMetaProseMarkers identify a model "I'll go look" non-answer that
// promises investigation rather than reporting an outcome.
var investigateLaterMetaProseMarkers = []string{
	"already checked earlier", "already retrieved earlier", "already inspected earlier",
	"let me examine", "let me inspect", "let me check", "i'll analyze", "i will analyze",
}

func ProjectWebReadResultFromToolEvidence(result guards.ApplyResult, ctx *guards.GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if RequestedActionClass(ctx) != agenttools.OperationWebRead {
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

func webReadOutcomeFromEvidence(ctx *guards.GuardContext) (string, bool) {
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
