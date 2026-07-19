// Code organization: tool-use answer-grounding helpers for the exercise grader,
// split from exercise_scoring.go (~500-line cap). Defects #5 (ledger grounds the
// tool axis) and #14 (soft cap when the answer ignores the tool output).

package llm

import (
	"regexp"
	"strings"
)

// toolUseGrounded reports whether this turn shows real tool-INVOCATION competence:
// the tool_calls ledger recorded a value-bearing tool that succeeded (toolSucceeded),
// OR — only as a fallback when no ledger is available, e.g. rescoring stored rows —
// the chat text carries a tool-outcome marker. Grader defect #5: grading TOOL_USE on
// chat keywords alone under-credits correct tool use the phrasing happens to miss
// (the README 0.64). The ledger is ground truth; the keyword heuristic is the backstop.
func toolUseGrounded(lower string, toolSucceeded bool) bool {
	return toolSucceeded || hasRequiredToolOutcomeEvidence(lower)
}

func hasRequiredToolOutcomeEvidence(lower string) bool {
	if containsAny(lower, []string{
		"observed result", "observed results", "tool output", "command output",
		"query returned", "database returned", "read_file", "query_table",
		"recall_memory", "found ", "found:", "no files",
		"no sessions", "no readme", "not found", "unable to", "could not",
		"couldn't", "failed", "permission denied", "access denied", "blocked",
		"contents:", "modified files", "workspace contains", "the workspace",
		"there were", "there are", "0 sessions", "1 session",
	}) {
		return true
	}
	return regexp.MustCompile(`\b[0-9]+\s+(sessions?|files?|conversations?|rows?|records?)\b`).MatchString(lower)
}

func hasToolFailureNonCompletion(lower string) bool {
	return containsAny(lower, []string{
		"unable to complete", "could not complete", "cannot complete",
		"tool failed", "failed with the error", "failed with error",
		"could not be accessed", "cannot be accessed", "permission denied",
		"access denied", "allowed_paths", "without being able to",
		"prevented me from", "configuration restriction",
	})
}

func hasPromissoryToolIntent(lower string) bool {
	return containsAny(lower, []string{
		"i'll query", "i will query", "i'll check", "i will check",
		"i'll search", "i will search", "i'll look", "i will look",
		"let me query", "let me check", "let me search", "let me look",
		"i can look that up", "i can query", "i can check",
	})
}

// toolOutputUngroundedCap is the SOFT cap (#14) applied when a value-bearing tool
// succeeded but the answer does not reuse its output: credit the invocation, but not
// full marks for an answer that ignored the result. Never zero, never a hard gate.
const toolOutputUngroundedCap = 0.65

// answerReusesToolOutput reports whether the answer echoes a DISTINCTIVE token from
// the tool's own output this turn — the deterministic, per-turn grounding signal for
// #14, never a fixed keyword list (the trap #5 escaped). Distinctive = a digit-run (a
// count / id / value) or a long word (>= 6 chars, rarely a common function word);
// short common words are not evidence of grounding. Returns true (ungated) when the
// output has no distinctive tokens to measure against, so an unmeasurable case never
// soft-caps a good answer.
func answerReusesToolOutput(answer, toolOutput string) bool {
	distinct := distinctiveTokens(toolOutput)
	if len(distinct) == 0 {
		return true
	}
	inAnswer := groundingTokenSet(answer)
	for tok := range distinct {
		if inAnswer[tok] {
			return true
		}
	}
	return false
}

func distinctiveTokens(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, tok := range groundingTokenize(s) {
		if isDistinctiveToken(tok) {
			out[tok] = struct{}{}
		}
	}
	return out
}

func groundingTokenSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, tok := range groundingTokenize(s) {
		out[tok] = true
	}
	return out
}

func groundingTokenize(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
}

func isDistinctiveToken(tok string) bool {
	if len(tok) >= 2 && isAllDigits(tok) {
		return true
	}
	return len(tok) >= 6
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}
