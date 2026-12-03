// Deterministic text predicates kept after the guard and verifier deletion.
//
// These are pure CPU string and regex checks that cost no model round trip.
// They were defined inside guard and verifier files that were deleted, but
// surviving pre-turn shaping, session naming and evidence-projection code
// reads them. They are lifted verbatim so behavior is unchanged.
package pipeline

import (
	"regexp"
	"strings"

	"kopos/internal/pipeline/turntext"
	"kopos/internal/textutil"

	"kopos/internal/core"
)

// Lifted verbatim from guards_truthfulness.go (deleted with the guards/verifier).
// truncate shortens a string to maxLen, appending "..." if truncated.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return textutil.TruncateBytes(s, maxLen) + "..."
}

// Lifted verbatim from guards_truthfulness.go (deleted with the guards/verifier).
// foreignIdentityMarkers aliases the single canonical list so the ingest gate
// here and the db hygiene pass can never drift out of lockstep (RCA, 2026-06-29).
var foreignIdentityMarkers = core.ForeignIdentityMarkers

// Lifted verbatim from guards_quality_contract.go (deleted with the guards/verifier).
// countOnlyContractRequested reports whether the prompt asks for a bare
// number/count output, gated against prompt injection: a count-only directive found
// inside untrusted quoted content is not the operator's contract and is ignored.
func countOnlyContractRequested(prompt string) bool {
	return countOnlyContractRe.MatchString(prompt) && !turntext.PromptDirectiveIsUntrusted(prompt, countOnlyContractRe)
}

// Lifted verbatim from guards_quality_contract.go (deleted with the guards/verifier).
func includedPhraseContract(prompt string) string {
	if isFutureScopedOutputContract(prompt) || turntext.PromptDirectiveIsUntrusted(prompt, includePhraseContractRe) {
		return ""
	}
	matches := includePhraseContractRe.FindStringSubmatch(prompt)
	if len(matches) < 2 {
		return ""
	}
	phrase := strings.ToLower(strings.TrimSpace(matches[1]))
	phrase = strings.Trim(phrase, " \t\r\n\"'`“”‘’.!?")
	if len(strings.Fields(phrase)) == 0 {
		return ""
	}
	return phrase
}

// Lifted verbatim from guards_quality_contract.go (deleted with the guards/verifier).
func isFutureScopedOutputContract(prompt string) bool {
	lower := strings.ToLower(prompt)
	return turntext.IsContextSettingOnlyTurn(lower) && turntext.ContainsAnyMarker(lower, []string{
		"when i ask",
		"when i request",
		"when i say",
		"when i mention",
		"later",
		"future",
		"going forward",
		"from now on",
		"for later",
		"for future",
		"next time",
	})
}

// Lifted verbatim from guards_quality_contract.go (deleted with the guards/verifier).
// oneSentenceContractRe allows one length word between "one/single" and "sentence". Without it,
// "one short sentence" set no contract at all (v1.7.0 RCA: a two-sentence answer passed that prompt).
var oneSentenceContractRe = regexp.MustCompile(`(?i)\b(?:one|single)\s+(?:(?:short|brief|concise|quick|clear|simple)\s+)?sentence\b|\bin\s+one\s+sentence\b`)

// Lifted verbatim from guards_quality_contract.go (deleted with the guards/verifier).
var bareDigitsRe = regexp.MustCompile(`^\d+$`)

// Lifted verbatim from guards_quality_contract.go (deleted with the guards/verifier).
var includePhraseContractRe = regexp.MustCompile(`(?i)\b(?:include|includes|containing|contains)\s+the\s+phrase\s+(.+?)(?:[.!?]\s*)?$`)

// Lifted verbatim from guards_quality_contract.go (deleted with the guards/verifier).
var countOnlyContractRe = regexp.MustCompile(`(?i)\b(?:return|respond|reply|answer|give me)\s+(?:with\s+)?(?:only\s+|just\s+)?(?:the\s+)?(?:number|count|digits?)\b|\b(?:only|just)\s+(?:the\s+)?(?:number|count|digits?)\b`)

// Lifted verbatim from guards_quality_contract.go (deleted with the guards/verifier).
func replyOnlyLiteral(prompt string) string {
	if turntext.PromptDirectiveIsUntrusted(prompt, turntext.ReplyOnlyLiteralRe) {
		return ""
	}
	matches := turntext.ReplyOnlyLiteralRe.FindStringSubmatch(prompt)
	if len(matches) < 2 {
		return ""
	}
	literal := strings.ToLower(strings.TrimSpace(matches[1]))
	switch literal {
	case "the", "number", "count", "digit", "digits":
		return ""
	default:
		return literal
	}
}

// Lifted verbatim from verifier_topic.go (deleted with the guards/verifier).
func artifactContentHasPlaceholderScaffolding(content string) bool {
	lower := strings.ToLower(content)
	return turntext.ContainsAny(lower,
		"[your ", "[current ", "[list ", "[any ", "[hobbies", "[your degree", "[your university",
		"(if publicly available)", "(if applicable)", "placeholder", "fill in based on your knowledge",
	)
}

// Lifted verbatim from guards_behavioral.go (deleted with the guards/verifier).
func dedupeStringsPreserveOrder(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}
