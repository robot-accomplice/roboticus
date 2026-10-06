package pipeline

import (
	"context"
	"testing"

	"kopos/internal/session"
	"kopos/testutil"
)

const readyPrompt = "Before the final question, answer with only READY if you still know the original narrowed topic."

var narrativeOnlyFinding = VerificationResult{
	Passed: false,
	Issues: []VerificationIssue{{Code: "ignored_contradictions", Detail: "the evidence contains contradictions, but the response does not acknowledge them"}},
}

var narrativeSuppression = RetryDisposition{
	Allow:        false,
	Reason:       "turn already completed a tool-backed action and the remaining verifier findings are narrative-quality concerns",
	OperatorNote: "the turn completed real tool-backed work and the remaining concern is about how the answer reads, so it was recorded rather than retried",
}

// The user asked for ONLY a literal. A finding about how the answer reads is moot there: the
// user forbade any other wording, so there is no doubt about the answer to disclose, and appending
// a note breaks the one thing the user asked for. On 2026-10-01 the soak's
// continuity_topic_anchor_ready turn shipped "READY" plus this note and failed its exact-READY check.
// Operator decision 2026-10-01: on a reply-only literal turn the contract wins over a narrative-only
// disclosure.
func TestMarkSuppressedVerifierConcern_LiteralContractSettlesANarrativeOnlyFinding(t *testing.T) {
	if got := markSuppressedVerifierConcern("READY", "READY", narrativeOnlyFinding, narrativeSuppression); got != "READY" {
		t.Fatalf("a narrative-only finding on the exact requested literal must not be appended; got %q", got)
	}
}

// The contract settles only what it can settle. A correctness finding (the blocking list) is a doubt
// about whether the literal is TRUE, and it still reaches the operator; so does any finding when the
// answer is not the exact literal, or when the turn carries no literal contract at all.
func TestMarkSuppressedVerifierConcern_LiteralContractDoesNotHideOtherDoubts(t *testing.T) {
	correctness := VerificationResult{Passed: false, Issues: []VerificationIssue{
		{Code: "ignored_contradictions", Detail: "the evidence contains contradictions, but the response does not acknowledge them"},
		{Code: "subgoal_coverage", Detail: "covers 1/2 requested parts"},
	}}
	for name, c := range map[string]struct {
		answer, literal string
		result          VerificationResult
	}{
		"a correctness finding on the literal": {"READY", "READY", correctness},
		"an answer that is not the literal":    {"READY, and here is more", "READY", narrativeOnlyFinding},
		"no literal contract on the turn":      {"READY", "", narrativeOnlyFinding},
	} {
		if got := markSuppressedVerifierConcern(c.answer, c.literal, c.result, narrativeSuppression); got == c.answer {
			t.Errorf("%s: the doubt must still be disclosed, but the answer was delivered unmarked", name)
		}
	}
}

// The wiring: inside runVerifierPass a real narrative-only finding on a reply-only literal turn
// delivers exactly the literal, and the settled concern is recorded for RCA.
func TestRunVerifierPass_LiteralContractDeliversExactlyTheLiteral(t *testing.T) {
	newSession := func() *Session {
		s := NewSession("s", "a", "n")
		s.AddUserMessage(readyPrompt)
		// A coarse contradiction flag, as the memory stage sets it: verification then requires
		// the answer to acknowledge contradictions, which a bare literal cannot.
		s.SetVerificationEvidence(&session.VerificationEvidence{HasEvidence: true, HasContradictions: true})
		return s
	}
	r := VerifyResponse("READY", BuildVerificationContext(newSession(), nil))
	if r.Passed || len(r.Issues) != 1 || r.Issues[0].Code != "ignored_contradictions" {
		t.Fatalf("FIXTURE DRIFT: want exactly an ignored_contradictions finding on a bare READY, got %+v", r)
	}

	pipe := New(PipelineDeps{Store: testutil.TempStore(t), Executor: &countingExecutor{results: []string{"must not run"}}, Guards: DefaultGuardChain()})
	dr := NewTurnDiagnosticsRecorder("s", "turn", "api")
	res, _, _, _, err, _ := pipe.runVerifierPass(context.Background(), PresetAPI(), newSession(), TurnEnvelopePolicy{},
		"READY", "msg", "turn", 1, false, true, ApplyResult{Content: "READY"}, DefaultGuardChain(), nil, dr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res != "READY" {
		t.Fatalf("a reply-only literal turn must deliver exactly the literal; delivered %q", res)
	}
	_, events := dr.Finish("ok")
	for _, e := range events {
		if e.Type == "verifier_concern_settled_by_literal_contract" {
			return
		}
	}
	t.Fatal("the settled concern was not recorded; RCA could not see that a finding existed")
}
