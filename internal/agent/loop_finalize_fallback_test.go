package agent

import (
	"context"
	"strings"
	"testing"
)

// sessionWithUnansweredTurn rebuilds the terminal state recorded in the 2026-08-12
// local-chat-host soak: a PRIOR turn that was answered, then a current turn that
// committed nothing and ran no tool.
func sessionWithUnansweredTurn() *Session {
	s := NewSession("sess-unanswered", "agent-1", "TestBot")
	s.AddUserMessage("Name a color.")
	s.AddAssistantMessage("Blue.", nil)
	s.AddUserMessage("Greet me briefly.")
	return s
}

// The stale-echo guard: with nothing produced this turn, the PREVIOUS turn's answer is
// never returned as this turn's (a stored codename answered "4." from the preceding
// "what is 2+2?"). An echoed answer is worse than a non-answer, because the operator
// cannot tell it apart from a real one.
func TestFinalizeContent_WithholdsPriorTurnContentWhenTheTurnProducedNothing(t *testing.T) {
	got := (&Loop{}).finalizeContent(context.Background(), sessionWithUnansweredTurn())

	if strings.Contains(got, "Blue.") {
		t.Fatalf("the prior turn's answer leaked as this turn's: %q", got)
	}
	if !strings.Contains(got, "wasn't able to produce an answer") {
		t.Fatalf("want the honest limitation when there is genuinely nothing to ship, got %q", got)
	}
}

// Tool evidence that yields nothing usable reports the honest limitation rather than
// inventing an answer from it.
func TestFinalizeContent_UnusableToolEvidenceReportsHonestly(t *testing.T) {
	s := sessionWithUnansweredTurn()
	s.AddToolResult("call-0", "browser_read_page", "   ", false)

	got := (&Loop{}).finalizeContent(context.Background(), s)

	if !strings.Contains(got, "didn't return anything I could build an answer from") {
		t.Fatalf("want the honest limitation when nothing usable came back, got %q", got)
	}
}

// Failed tool output must never be synthesized into the turn's answer.
//
// RECORDED: a glob_files call that failed returned "no files matched", which reads as
// text, and the readable-evidence branch shipped that machine noise as the answer. The
// fix reads the executor's OWN verdict (llm.Message.ToolFailed) rather than matching
// "Error:" in the output, which would break the day a tool rephrased its failure.
func TestFinalizeContent_NeverSynthesizesAnAnswerFromFailedToolResults(t *testing.T) {
	s := NewSession("sess-failed-tools", "agent-1", "TestBot")
	s.AddUserMessage("What default quality threshold should count as pass for benchmark rows?")
	s.AddToolResult("call-0", "glob_files", "no files matched", true)
	s.AddToolResult("call-1", "glob_files", "error: invalid glob pattern: pattern is required", true)

	got := (&Loop{}).finalizeContent(context.Background(), s)

	for _, leaked := range []string{"no files matched", "invalid glob pattern"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("failed tool output shipped as the turn's answer (%q): %q", leaked, got)
		}
	}
}

// A SUCCESSFUL tool result is still synthesized: the rule keys on the executor's verdict,
// not on how the output happens to read, so genuine evidence is unaffected.
func TestFinalizeContent_StillSynthesizesFromSuccessfulToolResults(t *testing.T) {
	s := NewSession("sess-ok-tools", "agent-1", "TestBot")
	s.AddUserMessage("Who is the CTO?")
	s.AddToolResult("call-0", "browser_read_page", "Jordan Blake Kessler, Chief Technology Officer, Springfield.", false)

	got := (&Loop{}).finalizeContent(context.Background(), s)

	if !strings.Contains(got, "Chief Technology Officer") {
		t.Fatalf("successful tool evidence must still be synthesized, got %q", got)
	}
}

// The unsynthesizable-evidence notice must not claim work the turn did not do.
//
// RECORDED (release soak 2026-08-13, session 611c62e1). Asked "Narrow it again to what
// happens after a user interrupts a topic with a tool request" -- a continuity question
// involving no sources at all -- the turn answered "I reached the sources but couldn't
// extract readable content from them". A framework notice that states something untrue
// about the turn is worse than a non-answer: it sends the operator looking for a source
// problem that does not exist, and it corrupts any RCA reading the transcript afterwards.
func TestUnsynthesizableFallback_DoesNotClaimToHaveReachedSources(t *testing.T) {
	if strings.Contains(strings.ToLower(unsynthesizableEvidenceFallback), "reached the sources") {
		t.Fatalf("the notice asserts source-reading that may never have happened: %q", unsynthesizableEvidenceFallback)
	}
	// The degradation marker the answer-fidelity live soak forbids must survive the
	// rewording, or the soak silently stops catching canned answers
	// (scripts/run-answer-fidelity-live-soak.py CANNED_MARKERS).
	if !strings.Contains(unsynthesizableEvidenceFallback, "can't give a grounded answer") {
		t.Fatalf("the notice lost the marker the live soak forbids: %q", unsynthesizableEvidenceFallback)
	}
}
