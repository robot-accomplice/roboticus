package pipeline

import (
	"kopos/internal/core"
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/perception"
	"kopos/internal/pipeline/tasksynth"
	"kopos/internal/pipeline/turnpolicy"
)

// communicationPolicy derives a turn policy the way production does: through the
// CLASSIFIED entry point. KOP-428 P2b moved the positive send signal from a keyword
// list to the communication head, so the unclassified entry point can no longer
// produce a send obligation and is the wrong seam for these tests.
func communicationPolicy(prompt string, cl classify.TurnClassification) turnpolicy.TurnEnvelopePolicy {
	synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 2, nil, cl)
	percept := perception.BuildPerceptionClassified(prompt, synthesis, cl)
	return turnpolicy.DeriveTurnEnvelopePolicyClassified(prompt, synthesis, percept, 2, cl, core.TurnEnvelopesConfig{})
}

// firingCommunicationHead is a classification the communication head would produce on
// an unambiguous send order. The margin is one step above the shipped cut, so the test
// fails if the cut moves above the value the soak measured.
func firingCommunicationHead() classify.TurnClassification {
	return classify.TurnClassification{Classified: true, CommunicationMargin: classify.TurnCommunicationThreshold + 0.001}
}

// Recorded defect (loyd, 2026-11-18 19:35:36 +04, Duncan Idaho): the user said
// "approved!  send it with me in CC"; the model answered "Sure, I will send the
// email to zack@outrider.ae with you in CC now." with finish_reason=stop and
// tool_calls=0, and that answer reached the operator. No tool_calls,
// approval_requests or mail_outbox row exists for that turn.
//
// Pre-response shaping could not act: requiredActionEvidenceForTurn returned an
// EMPTY obligation list for the turn, so no send tool was pinned and no proof
// was required. Shaping cannot enforce an obligation that was never set.
//
// This test pins the chain BELOW the head: head fires -> RequireCommunication ->
// data_write obligation. Whether the head fires on these words is measured by
// TestTurnCommunicationCalibrationSoak against the real embedder, because that is
// the only check that can fail when the exemplars or the cut move.
func TestRequiredActionEvidence_SendCommandRequiresDataWriteProof(t *testing.T) {
	for _, prompt := range []string{
		"approved!  send it with me in CC",
		"send a test email to jon@outrider.ae",
		"send the email to zack@outrider.ae with me in CC",
		"email zack the quarterly report",
		"reply to that message and copy me",
		"post that update in slack",
	} {
		policy := communicationPolicy(prompt, firingCommunicationHead())
		synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 2, nil, firingCommunicationHead())
		evidence := requiredActionEvidenceForTurn(policy, synthesis)
		if !containsString(evidence, string(agenttools.OperationDataWrite)) {
			t.Errorf("prompt %q: want %s obligation, got %v (profile=%q)",
				prompt, agenttools.OperationDataWrite, evidence, policy.ToolProfile)
		}
	}
}

// The counterweight to the case above, and the reason the signal keys on a
// COMMAND rather than on the word "send". Recorded 2026-08-12 (turn 657cdfe6):
// "Greet me briefly." retrieved the cron tool, took a scheduling obligation it
// could never discharge, and the operator received "I wasn't able to produce an
// answer". A question ABOUT sending must never take a send obligation.
//
// The head FIRES in this test. The lexical vetoes must still win. This is the
// precision floor KOP-428 P2b keeps under the head: the vetoes run first and decide
// NO on their own, because a false obligation stalls a turn that no answer can
// discharge, while a missed one costs only an execution note.
func TestRequiredActionEvidence_LexicalVetoBeatsAFiringHead(t *testing.T) {
	for _, prompt := range []string{
		"can you send email?",
		"did you send the email?",
		"how do i send an email from the cli?",
		"what is the smtp port?",
		"do not send it yet",
	} {
		policy := communicationPolicy(prompt, firingCommunicationHead())
		synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 2, nil, firingCommunicationHead())
		evidence := requiredActionEvidenceForTurn(policy, synthesis)
		if containsString(evidence, string(agenttools.OperationDataWrite)) {
			t.Errorf("prompt %q: must not take a %s obligation, got %v",
				prompt, agenttools.OperationDataWrite, evidence)
		}
	}
}

// The no-embedder path. An abstaining classification must take no obligation at all,
// whatever the words say. This matches every sibling head and keeps an embedder
// outage fail-closed: the turn loses the obligation, never gains a false one.
func TestRequiredActionEvidence_UnclassifiedTurnTakesNoSendObligation(t *testing.T) {
	for _, prompt := range []string{
		"send a test email to jon@outrider.ae",
		"Greet me briefly.",
	} {
		policy := communicationPolicy(prompt, classify.TurnClassification{})
		if policy.RequireCommunication {
			t.Errorf("prompt %q: an unclassified turn must take no send obligation", prompt)
		}
	}
}

// A send turn whose surface carries no send tool must be told to report that
// blocker, not left with an obligation it cannot discharge. This is the shape
// focusedWebReadExecutionNote already uses, and it is what keeps the obligation
// from deadlocking the turn.
func TestCommunicationExecutionNote_NoSendToolNamesTheBlocker(t *testing.T) {
	session := NewSession("s-comm", "a-comm", "comm")
	note := communicationExecutionNote(session)
	if !strings.Contains(note, "no message-sending tool is selected") {
		t.Errorf("note must name the tool-surface blocker, got %q", note)
	}
}
