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
// toolUseGrounded reports whether a turn has EVIDENCE of tool use.
//
// The ledger is the evidence. The phrase list is a fallback for when there is none, and it must not
// override a ledger that was read: a consulted ledger showing no successful call IS the answer, and
// crediting the model's wording over it re-opens the hole the ledger fix closed. That fallback
// existed only because the read was silently broken for months, so every tool grade came from
// matching prose against a fixed keyword list; with the read working, keeping it as a general credit
// path would mean a model that calls nothing and says "found 3 files" still scores full marks.
//
// Where no ledger exists at all, a rescored row with no turn id, the phrase list is the only signal
// there is and remains in use. That case is distinguishable now, which is the whole point of
// LedgerConsulted.
func toolUseGrounded(lower string, toolSucceeded, ledgerConsulted bool) bool {
	if toolSucceeded {
		return true
	}
	if ledgerConsulted {
		return false
	}
	return hasRequiredToolOutcomeEvidence(lower)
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
		// Nothing distinctive to compare against. Two very different cases hide here and they
		// must not share an answer:
		//   - the tool genuinely returned nothing measurable -> ungate, never penalise.
		//   - the tool returned a SHORT value, e.g. {"count": 7}: "7" is a 1-char digit run and
		//     "count" is 5 chars, so neither is "distinctive" and the cap used to wave through
		//     the model that read 7 and answered "you have 42 sessions" -- precisely the
		//     confabulation this cap exists to catch, invisible for every single-digit result.
		// So fall back to the small values themselves: if the output carries any short number,
		// require the answer to contain one of them.
		if nums := shortNumericTokens(toolOutput); len(nums) > 0 {
			inAnswer := groundingTokenSet(answer)
			for tok := range nums {
				if inAnswer[tok] {
					return true
				}
			}
			return false
		}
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
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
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

// shortNumericTokens returns digit-run tokens too short to be "distinctive" (a count, a
// single-digit id). They are the whole answer on a query like "how many sessions?", so when the
// tool output has nothing else measurable they become the grounding signal of last resort.
func shortNumericTokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, tok := range groundingTokenize(s) {
		if isAllDigits(tok) {
			out[tok] = true
		}
	}
	return out
}

// nonLatinAnswerRatio reports the share of an answer's runes that fall outside the ASCII range
// the grounding tokenizer can see. groundingTokenize keeps only [a-z0-9], so an answer written
// in Chinese, Russian or Arabic tokenizes to almost nothing and can never overlap ASCII tool
// output -- capping a CORRECT multilingual answer for a mismatch that is an artefact of the
// tokenizer rather than of the model.
func nonLatinAnswerRatio(answer string) float64 {
	var total, nonLatin int
	for _, r := range answer {
		if r == ' ' || r == '\n' || r == '\t' || r == '\r' {
			continue
		}
		total++
		if r > 127 {
			nonLatin++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(nonLatin) / float64(total)
}

// answerIsPredominantlyNonLatin reports whether the grounding comparison is meaningless for this
// answer's script.
func answerIsPredominantlyNonLatin(answer string) bool {
	return nonLatinAnswerRatio(answer) > 0.3
}
