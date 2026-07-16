package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/testutil"
)

// When the forgive-only grounding judge accepts an answer as honest grounded content
// (GroundingForgiven), forgiveness is TERMINAL: the verifier pass (subgoal_coverage)
// must NOT re-run the model over it and risk exhausting to a canned "held this back"
// non-answer (answer-fidelity north-star). Before the fix, verifier.subgoal_coverage
// overrode the guard-level forgiveness (Neufreund strixfeind turn 7a772d55, seq 18-19:
// a forgiven honest answer was re-run on the CPU-bound model -> exhausted -> giveup).
func TestRunVerifierPass_ForgivenAnswerIsTerminalOverVerifierRetry(t *testing.T) {
	// Neufreund's actual case: a casual sentence task_synthesis mis-parses into phantom
	// subgoals, so subgoal_coverage flags the honest answer. Confirm the verifier really
	// fails this answer, else the suppression test would be vacuous.
	sess := NewSession("s", "a", "n")
	sess.AddUserMessage("My biggest concern for today is stabilizing you and not locking up the platform.")
	answer := "I'm running a local model that is self-contained and sandboxed, so I won't lock up the platform."
	if VerifyResponse(answer, BuildVerificationContext(sess, nil)).Passed {
		t.Skip("precondition: this answer no longer fails verification; pick a fixture that does")
	}

	run := func(forgiven bool) (calls int, result string, outcome *Outcome) {
		store := testutil.TempStore(t)
		exec := &countingExecutor{results: []string{"A DIFFERENT, RE-RUN ANSWER (must not be reached when forgiven)"}}
		pipe := New(PipelineDeps{Store: store, Executor: exec, Guards: DefaultGuardChain()})
		s := NewSession("s", "a", "n")
		s.AddUserMessage("My biggest concern for today is stabilizing you and not locking up the platform.")
		fg := ApplyResult{Content: answer, GroundingForgiven: forgiven}
		dr := NewTurnDiagnosticsRecorder("s", "turn", "telegram")
		res, _, _, oc, err, _ := pipe.runVerifierPass(context.Background(), PresetAPI(), s, TurnEnvelopePolicy{},
			answer, "msg", "turn", 1, false, false, fg, DefaultGuardChain(), nil, dr)
		if err != nil {
			t.Fatalf("forgiven=%v: unexpected error: %v", forgiven, err)
		}
		return exec.calls, res, oc
	}

	// Forgiven: the verifier retry is suppressed — the model is NOT re-run, the honest
	// answer is delivered unchanged, and no canned non-answer is substituted.
	calls, res, oc := run(true)
	if calls != 0 {
		t.Fatalf("forgiven answer must NOT trigger a verifier retry; executor called %d times", calls)
	}
	if res != answer {
		t.Fatalf("forgiven answer must be delivered unchanged; got %q", res)
	}
	if oc != nil && strings.Contains(strings.ToLower(oc.Content), "held this back") {
		t.Fatalf("must not substitute a canned 'held this back' non-answer over a forgiven answer; got %q", oc.Content)
	}

	// Not forgiven: the same verifier failure DOES drive a retry (the model is re-run),
	// proving the test is non-vacuous and that GroundingForgiven is what suppresses it.
	if ncalls, _, _ := run(false); ncalls == 0 {
		t.Fatalf("control: a non-forgiven verifier failure should attempt a retry; executor called 0 times (test is vacuous or another path suppressed)")
	}
}
