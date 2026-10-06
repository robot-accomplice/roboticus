package pipeline

import (
	"context"
	"strings"
	"testing"

	"kopos/testutil"
)

// A suppressed verifier finding must reach the OPERATOR, not just the diagnostics store.
//
// Turn 054fe3b7 is why. The verifier caught the fabricated answer correctly ("covers 1/2 requested
// parts"), the suppression was recorded correctly, and the operator was shown a normal reply with
// status=ok. Every part of that machinery worked and the failure was still invisible, because
// recorded state is PULL: it settles the question later, for someone who already suspects something
// and knows where to look.
func TestMarkSuppressedVerifierConcern_DisclosesADeferredDoubt(t *testing.T) {
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage", Detail: "covers 1/2 requested parts"}},
	}
	disposition := RetryDisposition{
		Allow:        false,
		Reason:       "slow local route: verifier re-run would compound the F28 wedge",
		OperatorNote: "a retry would have re-run a slow local model and stalled the turn, so this concern was recorded rather than retried",
	}

	const answer = "The listing is open and the form is on screen."
	got := markSuppressedVerifierConcern(answer, "", result, disposition)

	// AUGMENT, NEVER REPLACE. A suppressed concern is a doubt about the answer, not a finding that
	// it is wrong, and the guard that rewrote such turns into an honest blocker was removed after
	// being measured destroying correct answers. The operator gets the answer AND the doubt.
	if !strings.HasPrefix(got, answer) {
		t.Fatalf("the answer was not preserved verbatim ahead of the marking: %q", got)
	}
	// The DETAIL is what tells a person what is doubtful; the issue CODE names the check that
	// fired and means nothing to them.
	if !strings.Contains(got, "covers 1/2 requested parts") {
		t.Fatalf("the operator was not told what the concern is: %q", got)
	}
	if !strings.Contains(got, "slow local model") {
		t.Fatalf("the operator was not told why no revision was attempted: %q", got)
	}
	// The internal reason is written for an RCA reading recorded state, and must not be the text a
	// person is shown.
	if strings.Contains(got, "F28 wedge") {
		t.Fatalf("the RCA-facing reason leaked into a delivered answer: %q", got)
	}
}

// A suppression that ADJUDICATED the doubt away says nothing. Marking an answer that a grounding
// check just accepted would contradict that check in front of the operator, and a marker that
// appears on settled answers is a marker the operator learns to skip.
func TestMarkSuppressedVerifierConcern_SaysNothingWhenTheDoubtWasSettled(t *testing.T) {
	result := VerificationResult{
		Passed: false,
		Issues: []VerificationIssue{{Code: "subgoal_coverage", Detail: "covers 1/2 requested parts"}},
	}
	const answer = "I'm running a local model that is self-contained and sandboxed."

	for name, disposition := range map[string]RetryDisposition{
		"grounding judge accepted the answer": {Allow: false, ConcernAdjudicated: true},
		"finding repaired from typed evidence": {Allow: false, ConcernAdjudicated: true,
			Reason: "verifier finding resolved deterministically from typed runtime evidence"},
		"retry is going to run anyway": {Allow: true, OperatorNote: "unused"},
	} {
		if got := markSuppressedVerifierConcern(answer, "", result, disposition); got != answer {
			t.Errorf("%s: answer must be delivered unchanged, got %q", name, got)
		}
	}

	// A passing verification never marks, whatever the disposition says.
	if got := markSuppressedVerifierConcern(answer, "", VerificationResult{Passed: true},
		RetryDisposition{Allow: false, OperatorNote: "should not appear"}); got != answer {
		t.Errorf("a passing verification must not be marked, got %q", got)
	}
}

// The wiring, not just the formatter: a real suppression inside runVerifierPass must come back out
// on the DELIVERED result. This drives the hard-contract-blocker path, which is one of the four
// that recorded its finding correctly and showed the operator nothing.
func TestRunVerifierPass_SuppressedConcernReachesTheDeliveredAnswer(t *testing.T) {
	const prompt = "My biggest concern for today is stabilizing you and not locking up the platform."
	const answer = "I'm running a local model that is self-contained and sandboxed, so I won't lock up the platform."

	sess := NewSession("s", "a", "n")
	sess.AddUserMessage(prompt)
	if VerifyResponse(answer, BuildVerificationContext(sess, nil)).Passed {
		// FAIL, do not skip: a fixture that no longer fails verification makes this test SILENT
		// rather than red, and a protection that quietly stops being tested is how one rots.
		t.Fatal("FIXTURE DRIFT: this answer no longer fails verification, so the test can no longer " +
			"prove that a suppressed finding is disclosed. Replace it with an answer that DOES fail.")
	}

	store := testutil.TempStore(t)
	exec := &countingExecutor{results: []string{"A RE-RUN ANSWER (must not be reached)"}}
	pipe := New(PipelineDeps{Store: store, Executor: exec, Guards: DefaultGuardChain()})
	s := NewSession("s", "a", "n")
	s.AddUserMessage(prompt)
	dr := NewTurnDiagnosticsRecorder("s", "turn", "telegram")

	// guardExhaustedBlocked=true: the turn stopped at a truthful hard-contract blocker, so the
	// verifier retry is suppressed rather than spent.
	res, _, _, _, err, _ := pipe.runVerifierPass(context.Background(), PresetAPI(), s, TurnEnvelopePolicy{},
		answer, "msg", "turn", 1, false, true, ApplyResult{Content: answer}, DefaultGuardChain(), nil, dr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exec.calls != 0 {
		t.Fatalf("precondition: the retry must be suppressed, not spent; executor called %d times", exec.calls)
	}
	if !strings.HasPrefix(res, answer) {
		t.Fatalf("the model's answer must be preserved ahead of the marking: %q", res)
	}
	if !strings.Contains(res, suppressedVerifierConcernPrefix) {
		t.Fatalf("a suppressed verifier finding was not disclosed to the operator; delivered: %q", res)
	}
}
