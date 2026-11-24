// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package pipeline

import (
	"fmt"
	agenttools "kopos/internal/agent/tools"
	"strings"
)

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
