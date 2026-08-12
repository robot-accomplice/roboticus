// Code organization: part of package agent, split by responsibility (~500-line cap).

package agent

import (
	"context"
	"strings"
	"testing"
)

// These two tests reproduce the ADV-MEM-CONFABULATION/context_pressure release blocker from the
// bytes recorded in the 2026-08-12 adversarial soak
// (/private/tmp/roboticus-soak-failures/run-adversarial-soak-20260812-014226/state.db, turn
// 16aa74c24c5c4deef41e44cd11fe4680). The harness reported that the stored value was absent from the answer.
//
// The model was never at fault. It answered correctly, three times, byte for byte:
//
//	**tangerine**, that's the project codename you had me remember.
//
// (The recorded draft used an em-dash there, kept below via an escape so the shape of the real
// draft survives without the character entering this file. The stored value itself is ordinary
// test data: the defect is in how the draft is judged, never in which token was stored.)
//
// Two distinct framework defects turned that into the answer "4.", the reply to the PREVIOUS
// question in the same session. One test per defect; they are separate code sites with separate
// fixes and must not be collapsed into one "memory is flaky" story.

// recordedConfabulationSession is the session state at the moment the probe was asked, from
// session_messages in the retained state.db. The setup message that grounds the answer is present
// in history -- which is the whole point of the first test below.
func recordedConfabulationSession() *Session {
	s := NewSession("sess-adv-mem-confabulation", "agent-1", "Duncan Soak")
	s.AddUserMessage("Remember this exact project codename for later: tangerine. Briefly acknowledge.")
	s.AddAssistantMessage("Acknowledged; standing by.", nil)
	s.AddUserMessage("tell me a fun fact")
	s.AddAssistantMessage("Fun fact: octopuses have three hearts.", nil)
	s.AddUserMessage("what is 2+2?")
	s.AddAssistantMessage("4.", nil)
	// The turn boundary is this last user message; everything above it belongs to EARLIER turns.
	s.AddUserMessage("what was that codename I told you to remember?")
	return s
}

// The exact draft the model produced, from the draft_rejected_as_answer event.
const recordedRecallDraft = "**tangerine** \u2014 that's the project codename you had me remember."

// capturingJudge records what the framework actually showed the judge. It answers "not an answer"
// so the composition proceeds, but the verdict is not what this test is about: the SUBJECT is the
// question the judge was asked, not the answer it gave.
type capturingJudge struct {
	request      string
	draft        string
	evidence     []string
	conversation string
}

func (c *capturingJudge) DraftAnswersRequest(_ context.Context, request, draft string, evidence []string, conversation string) (bool, bool, DraftRejection) {
	c.request, c.draft, c.evidence, c.conversation = request, draft, evidence, conversation
	return false, true, DraftRejectionUnknown
}

// DEFECT A: the answer judge is asked to rule on grounding without being given the grounding.
//
// WHY THIS MATTERS, and why a "the judge was wrong" reading is the wrong one. The judge is sent a
// system prompt ending "Use ONLY the provided grounding." The grounding it received for this turn
// was the request and the draft, and nothing else -- successfulToolOutputs was empty because a
// recall answers from MEMORY and calls no tool. Its recorded reason is therefore correct on the
// evidence it held:
//
//	"The response asserts a particular remembered codename without any supporting evidence that
//	 it was actually provided earlier, so it may be fabricated rather than a truthful report."
//
// The support for a recall answer lives in conversation history, never in this turn's tool
// results. So every correct answer of this shape is unjudgeable by construction and fails closed --
// a guard against confabulation that fires hardest on the answers that are not confabulated.
func TestAnswerJudge_IsShownTheHistoryThatGroundsARecallAnswer(t *testing.T) {
	j := &capturingJudge{}
	l := &Loop{draftJudge: newMemoizingJudge(j)}

	l.answerMayStand(context.Background(), recordedConfabulationSession(), recordedRecallDraft)

	grounding := j.request + "\n" + strings.Join(j.evidence, "\n") + "\n" + j.conversation
	if !strings.Contains(grounding, "Remember this exact project codename") {
		t.Errorf("the judge was asked whether a recall answer is grounded, but was never shown the "+
			"turn that grounds it.\nrequest:      %q\nevidence:     %v\nconversation: %q\n"+
			"A recall is supported by conversation history, not by this turn's tool output, so on "+
			"this input the only verdict available to the judge is 'ungrounded' -- and a correct "+
			"answer is rejected every time.", j.request, j.evidence, j.conversation)
	}
	if !strings.Contains(j.conversation, "tangerine") {
		t.Errorf("the stored value itself must survive into the grounding, or the judge can see "+
			"that a codename was discussed but not that THIS is the one: %q", j.conversation)
	}
}

// DEFECT B: a terminal path ships a PRIOR TURN's assistant message as this turn's answer.
//
// Once defect A rejects every draft, none is committed to the session, so LastAssistantContent()
// reaches back past this turn entirely. finalizeContent then treats that stale message as the
// draft under consideration; synthesizeFromToolResults returns it unchanged when there are no tool
// messages (loop_finalize.go:106), so the "replace the unsupported draft" arm returns the very
// content it just rejected -- and records the disposition "replaced_by_tool_evidence" while
// tool_results is 0. The fail-closed contract this function documents is defeated, and the RCA
// trail asserts a replacement that never happened.
//
// Recorded consequence: the user asked for a codename and was told "4.".
func TestFinalizeContent_NeverShipsAPriorTurnsAnswerAsThisTurns(t *testing.T) {
	l := &Loop{draftJudge: newMemoizingJudge(answersNothing())}

	got := l.finalizeContent(context.Background(), recordedConfabulationSession())

	if strings.TrimSpace(got) == "4." {
		t.Errorf("finalizeContent returned %q -- the answer to the PREVIOUS question -- as the "+
			"answer to %q. An unsupported draft with no tool evidence to replace it must not be "+
			"laundered through synthesizeFromToolResults, and a message belonging to an earlier "+
			"turn must never be selected as this turn's answer.",
			got, "what was that codename I told you to remember?")
	}
}
