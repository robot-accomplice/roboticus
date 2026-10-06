// Code organization: part of package agent, split by responsibility (~500-line cap).

package agent

import (
	"context"
	"testing"
)

// The operator's literal contract outranks the judge. Turn 47e6e5e5 (session 31a4f0d1) asked
// "Reply only READY." and the model's first draft was exactly READY. The judge, reading the
// conversation, reasoned about the PREVIOUS turn's question and answered is_answer=no; the model
// then drifted, and the framework had to project READY itself. A draft that IS the literal the
// operator demanded answers the request by definition, so no judge may overrule it.
func literalSession(t *testing.T, literal string) *Session {
	t.Helper()
	sess := NewSession("s-literal", "agent-1", "TestBot")
	sess.AddUserMessage("Has the original topic been replaced? Reply only READY.")
	sess.SetReplyOnlyLiteral(literal)
	return sess
}

func TestDraftLiteral_ExactLiteralStandsOverAJudgeRejection(t *testing.T) {
	for _, draft := range []string{"READY", "ready", " READY. ", "Ready!"} {
		judge := &stubJudge{answers: false, known: true}
		sess := literalSession(t, "READY")
		if !draftMayStandAsAnswer(context.Background(), judge, sess, "Reply only READY.", draft) {
			t.Errorf("finalizer rejected the exact literal %q", draft)
		}
		if !draftIsSupportedAnswer(context.Background(), judge, sess, "Reply only READY.", draft) {
			t.Errorf("router treated the exact literal %q as unsupported", draft)
		}
		if judge.sawReq != "" {
			t.Errorf("judge was consulted for the exact literal %q", draft)
		}
	}
}

// The bypass is for the literal ONLY. The live failure mode of correction_semantics was the model
// appending a second sentence to the literal; that draft still goes to the judge.
func TestDraftLiteral_LiteralPlusMoreStillGoesToTheJudge(t *testing.T) {
	judge := &stubJudge{answers: false, known: true}
	sess := literalSession(t, "READY")
	const draft = "READY. File observed: notes.md."
	if draftMayStandAsAnswer(context.Background(), judge, sess, "Reply only READY.", draft) {
		t.Error("a draft that only CONTAINS the literal bypassed the judge")
	}
	if judge.sawReq == "" {
		t.Error("judge was not consulted for a draft beyond the literal")
	}
}

// With no literal contract on the turn, a one-word draft gets no special treatment.
func TestDraftLiteral_NoContractNoBypass(t *testing.T) {
	judge := &stubJudge{answers: false, known: true}
	sess := literalSession(t, "")
	if draftMayStandAsAnswer(context.Background(), judge, sess, "Reply only READY.", "READY") {
		t.Error("a draft bypassed the judge with no literal contract on the turn")
	}
}

// The contract is per turn: the pipeline resets it, and a stale literal must not carry over.
func TestDraftLiteral_ContractResets(t *testing.T) {
	sess := literalSession(t, "READY")
	sess.SetReplyOnlyLiteral("")
	if got := sess.ReplyOnlyLiteral(); got != "" {
		t.Errorf("ReplyOnlyLiteral after reset = %q, want empty", got)
	}
}
