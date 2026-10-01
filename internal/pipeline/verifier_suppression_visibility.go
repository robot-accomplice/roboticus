// Code organization: part of package pipeline, split by responsibility (~500-line cap).
package pipeline

import (
	"strings"
)

// suppressedVerifierConcernPrefix opens the operator-visible marking. It is a constant so the
// delivery channels, the tests and any future renderer agree on one marker rather than each
// inventing a phrasing.
const suppressedVerifierConcernPrefix = "Not fully verified:"

// markSuppressedVerifierConcern appends an operator-visible note to an answer whose verifier
// finding was real and whose revision was suppressed.
//
// WHY THE ANSWER AND NOT JUST DIAGNOSTICS. Every suppression path already recorded its finding
// correctly, and turn 054fe3b7 is what that is worth on its own: the verifier caught the fabricated
// answer ("covers 1/2 requested parts"), the suppression was recorded, and the operator was shown a
// normal reply with status=ok. Recorded state is PULL. It settles the question afterwards, for
// someone who already suspects something and knows where to look, which is the opposite of the
// property the rule asks for.
//
// AUGMENT, NEVER REPLACE. The answer itself is preserved verbatim, following the same rule as the
// evidence projections: a suppressed verifier concern is a doubt about the answer, not a finding
// that it is wrong, and the guard that rewrote such turns into an honest blocker was removed after
// being measured destroying correct answers. The operator gets the answer AND the doubt, and
// decides.
//
// THE LITERAL CONTRACT SETTLES A NARRATIVE-ONLY DOUBT. literal is the turn's reply-only literal
// ("answer with only READY"), or empty. When the answer is exactly that literal and every finding is
// about how the answer reads (none is on the blocking list), the user has already fixed the wording,
// so there is no doubt about the answer to disclose, and a note would break the one thing the user
// asked for. A correctness finding is still disclosed. Operator decision 2026-10-01, after the soak's
// continuity_topic_anchor_ready turn shipped "READY" plus a contradictions note.
//
// It returns the answer unchanged when there is nothing to say, so callers can apply it
// unconditionally rather than each re-deriving when the marking applies.
func markSuppressedVerifierConcern(answer, literal string, result VerificationResult, disposition RetryDisposition) string {
	if result.Passed || disposition.Allow || disposition.ConcernAdjudicated {
		return answer
	}
	if literalContractSettlesConcern(answer, literal, result) {
		return answer
	}
	concerns := operatorFacingConcerns(result)
	if concerns == "" {
		return answer
	}
	note := suppressedVerifierConcernPrefix + " " + concerns + "."
	if n := strings.TrimSpace(disposition.OperatorNote); n != "" {
		note += " " + upperFirst(n) + "."
	}
	if strings.TrimSpace(answer) == "" {
		return note
	}
	return strings.TrimSpace(answer) + "\n\n" + note
}

// literalContractSettlesConcern reports whether a reply-only literal contract settles every finding:
// the answer is exactly the literal and no finding questions whether it is true.
func literalContractSettlesConcern(answer, literal string, result VerificationResult) bool {
	if literal == "" || strings.TrimSpace(answer) != literal || len(result.Issues) == 0 {
		return false
	}
	for _, issue := range result.Issues {
		if verifierRetryRemainsBlockingAfterProgress(issue.Code) {
			return false
		}
	}
	return true
}

// operatorFacingConcerns renders the verifier's findings for a person: the DETAIL of each issue,
// which describes what is doubtful about the answer, rather than the issue CODE, which names the
// check that fired. An issue carrying no detail contributes nothing rather than leaking its code
// into a delivered answer.
func operatorFacingConcerns(result VerificationResult) string {
	seen := make(map[string]bool, len(result.Issues))
	details := make([]string, 0, len(result.Issues))
	for _, issue := range result.Issues {
		d := strings.TrimSpace(issue.Detail)
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		details = append(details, strings.TrimSuffix(d, "."))
	}
	return strings.Join(details, "; ")
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
