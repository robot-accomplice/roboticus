package pipeline

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
)

// Recorded defect (loyd, 2026-11-18 19:35:36 +04, Duncan Idaho): the user said
// "approved!  send it with me in CC"; the model answered "Sure, I will send the
// email to zack@outrider.ae with you in CC now." with finish_reason=stop and
// tool_calls=0, and that answer reached the operator. No tool_calls,
// approval_requests or mail_outbox row exists for that turn.
//
// The agent-side evidence guard could not fire: requiredActionEvidenceForTurn
// returned an EMPTY obligation list for the turn, so
// reflectionMissingRequiredActionEvidence iterated nothing. The guard cannot
// catch an unkept promise that was never made a requirement.
func TestRequiredActionEvidence_SendCommandRequiresDataWriteProof(t *testing.T) {
	for _, prompt := range []string{
		"approved!  send it with me in CC",
		"send a test email to jon@outrider.ae",
		"send the email to zack@outrider.ae with me in CC",
		"email zack the quarterly report",
		"reply to that message and copy me",
		"post that update in slack",
	} {
		synthesis := SynthesizeTaskState(prompt, 2, nil)
		policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 2)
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
func TestRequiredActionEvidence_SendQuestionTakesNoObligation(t *testing.T) {
	for _, prompt := range []string{
		"can you send email?",
		"did you send the email?",
		"how do i send an email from the cli?",
		"what is the smtp port?",
		"do not send it yet",
		"Greet me briefly.",
	} {
		synthesis := SynthesizeTaskState(prompt, 2, nil)
		policy := DeriveTurnEnvelopePolicy(prompt, synthesis, 2)
		evidence := requiredActionEvidenceForTurn(policy, synthesis)
		if containsString(evidence, string(agenttools.OperationDataWrite)) {
			t.Errorf("prompt %q: must not take a %s obligation, got %v",
				prompt, agenttools.OperationDataWrite, evidence)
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
