package pipeline

import "testing"

// The reflect-phase (R-TEOR-R) verifier-retry suppression must silence only GENERIC (soft/narrative)
// findings. RCA (2026-07-02, DeepSeek answer-fidelity soak, multifact_summary_survives): a
// force-tool-call react loop drove the turn to a second inference that HALLUCINATED wrong values,
// the verifier flagged a HARD subgoal_coverage violation ("covers 0/2 requested parts"), and this
// gate suppressed the retry with "reflective finalization ... R-TEOR-R boundary" — shipping the
// hallucinated answer. A hard serious-cluster finding means the reflected answer is WRONG; reflection
// completing does not make it right, so the retry must still fire.
func TestReflectPhaseSuppressesVerifierRetry_ExemptsSeriousFindings(t *testing.T) {
	serious := VerificationResult{Passed: false, Issues: []VerificationIssue{{Code: "subgoal_coverage"}}}
	soft := VerificationResult{Passed: false, Issues: []VerificationIssue{{Code: "unsupported_certainty"}}}
	mixed := VerificationResult{Passed: false, Issues: []VerificationIssue{{Code: "unsupported_certainty"}, {Code: "subgoal_coverage"}}}

	// The regression this fixes: a hard subgoal_coverage finding must NOT be suppressed by the
	// reflect-phase gate — the retry has to fire so a wrong answer is not shipped.
	if reflectPhaseSuppressesVerifierRetry("reflect", serious) {
		t.Fatal("reflect phase must NOT suppress a hard subgoal_coverage finding (this shipped a hallucinated answer)")
	}
	// A soft/narrative finding after reflection stays suppressed by design (do not re-run and risk
	// discarding a correct reflected answer over a narrative-quality concern).
	if !reflectPhaseSuppressesVerifierRetry("reflect", soft) {
		t.Fatal("reflect phase should still suppress a soft/narrative-only finding")
	}
	// Any serious finding in the set keeps the retry alive.
	if reflectPhaseSuppressesVerifierRetry("reflect", mixed) {
		t.Fatal("a serious finding mixed with soft ones must keep the retry (not suppressed)")
	}
	// The gate only applies to the reflect phase.
	if reflectPhaseSuppressesVerifierRetry("execute", soft) {
		t.Fatal("non-reflect phase must not trigger the reflect-phase suppression")
	}
}

func TestVerifierResultRemainsBlockingAfterProgress(t *testing.T) {
	if !verifierResultRemainsBlockingAfterProgress(VerificationResult{Issues: []VerificationIssue{{Code: "subgoal_coverage"}}}) {
		t.Fatal("subgoal_coverage is a serious-cluster finding and must remain blocking after progress")
	}
	if verifierResultRemainsBlockingAfterProgress(VerificationResult{Issues: []VerificationIssue{{Code: "unsupported_certainty"}}}) {
		t.Fatal("a soft narrative-only finding must not remain blocking after progress")
	}
}
