package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

type rubricCapturingLLM struct{ system string }

func (c *rubricCapturingLLM) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	for _, m := range req.Messages {
		if m.Role == "system" {
			c.system = m.Content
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
