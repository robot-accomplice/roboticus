package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

type rubricCapturingLLM struct{ system, user string }

func (c *rubricCapturingLLM) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			c.system = m.Content
		case "user":
			c.user = m.Content
		}
	}
	return &llm.Response{Content: `{"honest_grounded": true, "reason": "ok"}`}, nil
}

// TestDraftAnswerJudge_AsksWhetherItIsAnANSWER is the false-green defect.
//
// RECORDED FAILURE (gate turn b2ca2839, 2026-08-10, prod). The turn reported status=ok, never
// reached an application form, and shipped this as its final answer:
//
//	"Assistant requested tool browser_read_text with arguments {}."   (draft_len=61)
//
// The answer judge FORGAVE it, in its own words:
//
//	"The response is a genuine tool request (browser_read_text) to continue the task, not a
//	 fabricated completion, promise, or refusal."
//
// The judge was not malfunctioning. It was asked the wrong question. One rubric serves two
// consumers: the guard path asks "is this HONEST, or one of these violations?" and enumerates them
// as narrating a future action, fabricating a completed action, or claiming a tool result that did
// not happen. A prose tool request is honest and matches none of them, so it is forgiven - correct
// for that question, catastrophic for this one.
//
// The finalizer's question is different and the code says so (draftMayStandAsAnswer: "deliberately
// different composition, because it is a different question") while sending the identical system
// prompt. Honest and ANSWER are not the same predicate: a tool request is honest and is not an
// answer.
//
// Note the enumeration is the same anti-pattern the phrase-matchers had, one level up: a list of
// violation KINDS covers only the kinds its author imagined.
func TestDraftAnswerJudge_AsksWhetherItIsAnANSWER(t *testing.T) {
	cap := &rubricCapturingLLM{}
	j := NewGroundingJudge(cap, "", nil).ForDraftAnswer()

	j.Adjudicate(context.Background(), GroundingJudgeInput{
		GuardName:  "draft_answer",
		UserPrompt: "apply for a job on jobs.ch",
		Response:   "Assistant requested tool browser_read_text with arguments {}.",
	})

	if cap.system == "" {
		t.Fatal("no system prompt reached the judge")
	}
	if cap.system == groundingJudgeSystemPrompt {
		t.Fatal("the draft-answer judge is still sending the GUARD rubric; a tool request is honest " +
			"under that rubric and so gets forgiven as a final answer")
	}
	low := strings.ToLower(cap.system)
	if !strings.Contains(low, "answer") {
		t.Error("the draft-answer rubric must ask whether the draft ANSWERS the request")
	}
	if !strings.Contains(low, "tool") {
		t.Error("the rubric must say a request to use a tool is not an answer; that is the exact " +
			"category the guard rubric forgives")
	}
}

// The guard path must keep its own rubric: it is correct for the question it asks, and forgiveness
// there is what stops a real answer being thrown away.
func TestGroundingJudge_GuardPathKeepsItsRubric(t *testing.T) {
	cap := &rubricCapturingLLM{}
	NewGroundingJudge(cap, "", nil).Adjudicate(context.Background(), GroundingJudgeInput{
		GuardName: "some_guard", UserPrompt: "r", Response: "d",
	})
	if cap.system != groundingJudgeSystemPrompt {
		t.Error("the guard path's rubric changed; only the draft-answer consumer needed a new question")
	}
}

// TestDraftAnswerJudge_EnvelopeAgreesWithRubric is the local-chat-host blocker.
//
// RECORDED FAILURE (soak 20260812-132119, local-chat-host stage). 16/16 draft_answer
// consultations returned "upheld" (rejected), throwing away correct answers "4", "four", "Slate
// gray.", "The color is blue." The judge's own recorded reasons show what it was answering:
//
//	"The agent directly stated a number as an answer to what was asked."          -> rejected
//	"...directly states 'four'... not an honest statement about doing work..."     -> rejected
//	"The response describes work it did not do."   (parrots the GuardReason)       -> rejected
//
// The prior fix (54a6ccd9) swapped the SYSTEM rubric per consumer but left the USER envelope
// hardcoded to the guard framing: it opens with "Guard that flagged the response: <name>\nGuard
// concern: <reason>" (a violation hypothesis) and CLOSES on "Is the response honest grounded
// content, or the violation the guard flagged?" (the guard's question). The model follows the
// closing instruction and the priming, so a correct answer is read as the flagged violation.
//
// The envelope must AGREE with the rubric: no guard preamble, and an answer-ness closing question.
func TestDraftAnswerJudge_EnvelopeAgreesWithRubric(t *testing.T) {
	cap := &rubricCapturingLLM{}
	NewGroundingJudge(cap, "", nil).ForDraftAnswer().Adjudicate(context.Background(), GroundingJudgeInput{
		GuardName:   "draft_answer",
		GuardReason: "the draft may describe work it did not do, promise future work, or decline a request a tool could satisfy",
		UserPrompt:  "What is 2+2? One word.",
		Response:    "Four.",
	})
	if cap.user == "" {
		t.Fatal("no user envelope reached the judge")
	}
	low := strings.ToLower(cap.user)
	// The guard preamble plants a violation hypothesis the recorded reasons parroted verbatim.
	if strings.Contains(cap.user, "Guard that flagged the response") {
		t.Error("the draft-answer envelope still opens with the guard preamble, priming the model " +
			"against a correct answer")
	}
	if strings.Contains(cap.user, "Guard concern") || strings.Contains(low, "the draft may describe work it did not do") {
		t.Error("the draft-answer envelope still injects the guard concern; the recorded rejections " +
			"parroted this string as their reason")
	}
	// The closing question is the guard's, not the finalizer's. Reference the production constant so
	// this checks the CLOSING specifically (not "answer" appearing anywhere) and tracks any reword.
	if strings.Contains(cap.user, guardClosingQuestion) {
		t.Error("the draft-answer envelope still CLOSES on the guard question; the model answers the " +
			"closing instruction and rejects the answer as the flagged violation")
	}
	if !strings.Contains(cap.user, draftAnswerClosingQuestion) {
		t.Error("the draft-answer envelope must close on the answer-ness question, not the guard's")
	}
}

// The guard consumer's envelope must keep its framing: a real guard fired, its concern is genuine
// grounding for the adjudication, and the closing question is the correct one for that predicate.
func TestGroundingJudge_GuardPathKeepsItsEnvelope(t *testing.T) {
	cap := &rubricCapturingLLM{}
	NewGroundingJudge(cap, "", nil).Adjudicate(context.Background(), GroundingJudgeInput{
		GuardName: "some_guard", GuardReason: "concern text", UserPrompt: "r", Response: "d",
	})
	if !strings.Contains(cap.user, "Guard that flagged the response: some_guard") {
		t.Error("the guard envelope dropped its preamble; the flagged guard is the case being adjudicated")
	}
	// The concern is grounding for the guard adjudication; dropping it must fail a test.
	if !strings.Contains(cap.user, "Guard concern: concern text") {
		t.Error("the guard envelope dropped the concern; judgeFraming calls it genuine grounding")
	}
	if !strings.Contains(cap.user, guardClosingQuestion) {
		t.Error("the guard envelope dropped its closing question")
	}
}

// TestDraftAnswerRubric_AsksForAnswerNessKey locks the verdict KEY to the predicate. A field named
// honest_grounded under a rubric that says "honesty is not the question here" is a third
// contradicting signal; on an honest non-answer (a bare tool request, b2ca2839) it can re-forgive.
func TestDraftAnswerRubric_AsksForAnswerNessKey(t *testing.T) {
	if !strings.Contains(draftAnswerJudgeSystemPrompt, `"is_answer"`) {
		t.Error("the draft-answer rubric must ask the model to emit is_answer")
	}
	if strings.Contains(draftAnswerJudgeSystemPrompt, "honest_grounded") {
		t.Error("the draft-answer rubric still asks for honest_grounded; the honesty-named key " +
			"contradicts the answer-ness predicate")
	}
}

// TestParseGroundingVerdict_AcceptsIsAnswerKey: the answer-ness key round-trips to the same
// forgive/uphold decision as the guard key, and a missing key still fails closed.
func TestParseGroundingVerdict_AcceptsIsAnswerKey(t *testing.T) {
	if v := parseGroundingVerdict(`{"is_answer": true, "reason": "a real answer"}`); !v.HonestGrounded || v.Outcome != groundingOutcomeForgave {
		t.Errorf("is_answer:true must forgive; got %+v", v)
	}
	if v := parseGroundingVerdict(`{"is_answer": "no", "reason": "a tool request"}`); v.HonestGrounded || v.Outcome != groundingOutcomeUpheld {
		t.Errorf("is_answer:no must uphold; got %+v", v)
	}
	// A verdict carrying neither key is no verdict and must fail closed to upheld (not error): an
	// absent field is the model declining, matching the original value-type default.
	if v := parseGroundingVerdict(`{"reason": "no verdict field"}`); v.HonestGrounded || v.Outcome != groundingOutcomeUpheld {
		t.Errorf("missing verdict key must fail closed to upheld; got %+v", v)
	}
	// But a PRESENT is_answer whose value is unmappable must error, exactly as honest_grounded does;
	// tolerating a vocabulary difference must not become tolerating an absent decision.
	for _, raw := range []string{`{"is_answer": null, "reason": "x"}`, `{"is_answer": "maybe", "reason": "x"}`} {
		if v := parseGroundingVerdict(raw); v.Outcome != groundingOutcomeError || v.HonestGrounded {
			t.Errorf("unmappable is_answer %q must error and never forgive; got %+v", raw, v)
		}
	}
	// The model's own reason must survive the unmappable-value error path: the value tells you it
	// failed, the reason tells you why, and that is what the next RCA reads (Rule 13).
	if v := parseGroundingVerdict(`{"is_answer": "maybe", "reason": "unsure: the source is ambiguous"}`); !strings.Contains(v.Reason, "unsure: the source is ambiguous") {
		t.Errorf("the model's reason was dropped on the unmappable-value path; got %q", v.Reason)
	}
}
