package agent

import (
	"context"
	"testing"
)

// A turn the FRAMEWORK answered must say so on the turn, not only in its prose.
//
// WHY (#437, and the 2026-08-12 local-chat-host soak). The honest-limitation fallbacks are written
// into the SAME content field a model answer occupies. The HTTP terminal-failure path marks its
// notices content_origin=framework_failure_notice and the behavior soak refuses to grade those --
// but the LOOP's own fallbacks were marked by nothing, so a turn that answered nothing reached the
// gate indistinguishable from one that answered. In the recorded run 4 of 9 turns were framework
// notices and every one counted as a passing local turn.
//
// The alternative is matching the prose, which is the banned reconstruction: internal/llm already
// had to grep English for this exact fact, against phrases production no longer even emits.
func TestFinalizeContent_MarksTheTurnWhenTheFrameworkAuthorsTheAnswer(t *testing.T) {
	t.Run("no answer produced", func(t *testing.T) {
		s := sessionWithRejectedTurn()
		got := (&Loop{}).finalizeContent(context.Background(), s)

		if got != noAnswerProducedFallback {
			t.Fatalf("precondition: want the no-answer fallback, got %q", got)
		}
		if !s.AnswerFrameworkAuthored() {
			t.Fatal("the framework wrote this turn's answer and the turn does not say so")
		}
	})

	t.Run("unsynthesizable tool evidence", func(t *testing.T) {
		s := sessionWithToolResults("   ")
		got := (&Loop{}).finalizeContent(context.Background(), s)

		if got != unsynthesizableEvidenceFallback {
			t.Fatalf("precondition: want the unsynthesizable fallback, got %q", got)
		}
		if !s.AnswerFrameworkAuthored() {
			t.Fatal("the framework wrote this turn's answer and the turn does not say so")
		}
	})
}

// The other direction, so the mark cannot be widened into meaninglessness: a turn whose answer came
// from the MODEL is not marked -- including a draft the judge rejected but that shipped anyway,
// because those are the model's own words and a grader must hold them to model standards.
func TestFinalizeContent_DoesNotMarkAModelAuthoredAnswer(t *testing.T) {
	t.Run("committed model answer", func(t *testing.T) {
		s := NewSession("s-model", "agent-1", "TestBot")
		s.AddUserMessage("Name a color.")
		s.AddAssistantMessage("Blue.", nil)

		l := &Loop{draftJudge: newMemoizingJudge(&stubJudge{answers: true, known: true})}
		if got := l.finalizeContent(context.Background(), s); got != "Blue." {
			t.Fatalf("precondition: want the model's answer, got %q", got)
		}
		if s.AnswerFrameworkAuthored() {
			t.Fatal("a model answer was marked as framework-authored")
		}
	})

	t.Run("quality-rejected draft that shipped", func(t *testing.T) {
		s := sessionWithRejectedTurn()
		l := &Loop{}
		l.rememberRejectedDraft("Hello there! How can I assist you today?", DraftRejectionQuality)

		if got := l.finalizeContent(context.Background(), s); got != "Hello there! How can I assist you today?" {
			t.Fatalf("precondition: want the shipped draft, got %q", got)
		}
		if s.AnswerFrameworkAuthored() {
			t.Fatal("the model's own draft was marked framework-authored; a grader must still judge it as the model's")
		}
	})
}
