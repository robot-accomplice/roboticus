// Code organization: part of package pipeline, split by responsibility (~500-line cap).

package pipeline

import "testing"

// RECORDED (suite at c914f0db, correction_semantics, 3 of 3 attempts). On the bundled 3B the
// one-sentence contract exhausted at once (a local route allows no guard re-run, F28) and
// oneSentenceCorrectionOutcomeForGuardExhaustion replaced the model's reply with the canned
// "I observed `abc-contract-soak.md` in docs/testing.". That breaks the operator rule recorded in
// blockedOutcomeForGuardExhaustion (2026-06-26): a guard-exhausted turn HAS a model response, so it
// delivers that response. Replay showed re-asking does not help either (one retry: 4/12 and 1/12).
// The reply below is the model's, verbatim; it is what the operator must receive.
func TestGuardExhaustion_OneSentenceViolationDeliversTheModelsReply(t *testing.T) {
	result := ApplyResult{
		Content:        "The most relevant section of the testing docs for release behavior is \"Behavioral Soak Suite (release gate)\" within `release-procedure.md`. I also observed `abc-contract-soak.md` in the directory.",
		RetryRequested: true,
		RetryReason:    "response violated one-sentence output contract",
		Violations:     []string{"output_contract"},
	}
	ctx := &GuardContext{
		UserPrompt:        "I asked for a section within the docs, not a filename. Continue the same task in one sentence and name one docs/testing file you observed.",
		PreviousAssistant: "Observed via `glob_files`: `abc-contract-soak.md`.",
		InspectionRoots:   []string{"/Users/jmachen/code/outrider/kopos-engine/docs/testing"},
	}
	if content, kind := deliverGuardExhaustionOutcome(result, ctx); kind != guardExhaustionNone || content != "" {
		t.Fatalf("a sentence-count violation substituted framework text %q (kind %v); the model's reply must be delivered", content, kind)
	}
}
