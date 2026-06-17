package pipeline

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestAnchorVerifierRetryToCurrentRequest_KeepsRetryOnCurrentQuestion pins the
// answer-fidelity intent (R-120-16): a verifier retry re-runs over the full
// session, so it must be re-anchored to the user's CURRENT request. Without the
// anchor a retry can drift to a confusable adjacent earlier question and
// overwrite a correct answer (RCA: continuity_benchmark_threshold_recall — a
// retry of a correct "0.50" answered a prior "by the way" question with "No.").
func TestAnchorVerifierRetryToCurrentRequest_KeepsRetryOnCurrentQuestion(t *testing.T) {
	current := "What is the committed default pass-threshold value?"
	retry := "Your answer was not grounded in the gathered evidence; revise it."

	got := anchorVerifierRetryToCurrentRequest(current, retry)

	if !strings.Contains(got, current) {
		t.Fatalf("anchor must embed the CURRENT request verbatim so the retry cannot drift; got:\n%s", got)
	}
	if !strings.Contains(got, retry) {
		t.Fatalf("anchor must preserve the original retry message; got:\n%s", got)
	}
	// The current-request anchor must precede the retry guidance so the model
	// reads the target question before the correction.
	if strings.Index(got, current) > strings.Index(got, retry) {
		t.Fatalf("the current-request anchor must come before the retry guidance; got:\n%s", got)
	}
}

// TestAnchorVerifierRetryToCurrentRequest_EmptyPromptPassthrough: with no current
// request to anchor to, the retry message is returned unchanged — the anchor is
// additive and never fabricates a target.
func TestAnchorVerifierRetryToCurrentRequest_EmptyPromptPassthrough(t *testing.T) {
	retry := "revise against the evidence"
	if got := anchorVerifierRetryToCurrentRequest("   ", retry); got != retry {
		t.Fatalf("empty/whitespace prompt must pass the retry message through unchanged; got %q", got)
	}
}

// TestAnchorVerifierRetryToCurrentRequest_TruncationIsRuneSafe: a long request is
// truncated for the anchor, but truncation must never split a multi-byte rune —
// the same fact-preservation/rune-safety invariant the rest of the answer-fidelity
// work enforces. A corrupted anchor would weaken (not strengthen) the retry target.
func TestAnchorVerifierRetryToCurrentRequest_TruncationIsRuneSafe(t *testing.T) {
	// 400 multi-byte runes (each "é" is 2 bytes) forces truncation at the 300-rune
	// boundary, which lands mid-byte under naive byte slicing.
	long := strings.Repeat("é", 400)

	got := anchorVerifierRetryToCurrentRequest(long, "revise")

	if !utf8.ValidString(got) {
		t.Fatalf("anchor truncation produced invalid UTF-8 (mid-rune cut)")
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("a request over the rune cap must be truncated with an ellipsis marker")
	}
}
