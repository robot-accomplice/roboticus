package pipeline

import (
	"roboticus/internal/core"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turnpolicy"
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
// email to zack@example.com with you in CC now." with finish_reason=stop and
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
		"send a test email to jon@example.com",
		"send the email to zack@example.com with me in CC",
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
		"send a test email to jon@example.com",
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

// Recorded defect (local instance, 2026-12-05 09:18, Duncan Idaho over Telegram): the user
// wrote "good morning, Duncan!". The communication head fired (margin +0.0181 against the
// +0.016 cut), the turn took a hard send obligation, the pipeline injected "This turn
// instructs you to send a message, but no message-sending tool is selected. Report that
// concrete tool-surface blocker", and the agent answered the greeting with that blocker.
// The margins below are the ones the live bundled embedder gives for those exact bytes.
//
// No communication cut separates greetings from greeting-shaped orders, so the social head
// decides the TIER: a social-leaning turn gets no obligation and only a conditional note.
func TestCommunicationObligation_GreetingThatFiresTheHeadTakesNoObligation(t *testing.T) {
	const greeting = "good morning, Duncan!"
	cl := classify.TurnClassification{Classified: true, CommunicationMargin: 0.0181, IntentSocialMargin: 0.1096}
	if !cl.LeansCommunicationCommand() {
		t.Fatal("fixture drift: the recorded margin no longer fires the head, so this test proves nothing")
	}
	policy := communicationPolicy(greeting, cl)
	if policy.RequireCommunication {
		t.Fatal("a greeting took the hard send obligation: the agent will answer it with a missing-send-tool blocker")
	}
	if !policy.SuggestCommunication {
		t.Fatal("a firing head on a social turn must still leave the conditional note, so a greeting-shaped order (\"tell sarah good morning\") can be sent")
	}
	synthesis := tasksynth.SynthesizeTaskStateClassified(greeting, 2, nil, cl)
	if evidence := requiredActionEvidenceForTurn(policy, synthesis); containsString(evidence, string(agenttools.OperationDataWrite)) {
		t.Errorf("a greeting carries a %s obligation %v: tool choice is forced and the turn cannot finalize on a greeting", agenttools.OperationDataWrite, evidence)
	}

	pc := &pipelineContext{session: NewSession("s-greet", "a-greet", "greet"), policy: policy, content: greeting}
	p := &Pipeline{}
	p.stageToolExecutionNote(pc)
	note := pc.session.TurnExecutionNote()
	if strings.Contains(note, "no message-sending tool is selected") || strings.Contains(note, "This turn instructs you to send") {
		t.Errorf("a greeting was told it is a send order: %q", note)
	}
	if !strings.Contains(note, "answer it normally") {
		t.Errorf("the conditional note is missing: %q", note)
	}
}

// Control: a send order that does NOT lean social keeps the hard obligation. Margins are the
// live embedder's for "send the draft to the landlord now".
func TestCommunicationObligation_NonSocialOrderKeepsTheObligation(t *testing.T) {
	const order = "send the draft to the landlord now"
	cl := classify.TurnClassification{Classified: true, CommunicationMargin: 0.0329, IntentSocialMargin: -0.0367}
	policy := communicationPolicy(order, cl)
	if !policy.RequireCommunication || policy.SuggestCommunication {
		t.Fatalf("a non-social send order lost the hard obligation: require=%v suggest=%v", policy.RequireCommunication, policy.SuggestCommunication)
	}
	synthesis := tasksynth.SynthesizeTaskStateClassified(order, 2, nil, cl)
	if evidence := requiredActionEvidenceForTurn(policy, synthesis); !containsString(evidence, string(agenttools.OperationDataWrite)) {
		t.Errorf("want %s obligation, got %v", agenttools.OperationDataWrite, evidence)
	}
}

// Recorded defect (local Mac, 2026-12-27, turn a8b61c7b): sharing past-tense background
// context ("they told me that they were going to fund...") fired LeansCommunicationCommand
// on a non-social turn and injected a missing-send-tool refusal (#457).
func TestCommunicationObligation_ReportedSpeechNarrativeTakesNoObligation(t *testing.T) {
	for _, prompt := range []string{
		`This is also relevant because they told me that they were going to fund the development of Roboticus, but they wanted to rename it to "Copos".`,
		"Here's the information about UAE. They told me they would cover relocation.",
		"She told me that the contract is still under review.",
	} {
		policy := communicationPolicy(prompt, firingCommunicationHead())
		if policy.RequireCommunication || policy.SuggestCommunication {
			t.Errorf("narrative prompt %q took communication policy (require=%v suggest=%v)",
				prompt, policy.RequireCommunication, policy.SuggestCommunication)
		}
		synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 2, nil, firingCommunicationHead())
		if evidence := requiredActionEvidenceForTurn(policy, synthesis); containsString(evidence, string(agenttools.OperationDataWrite)) {
			t.Errorf("narrative prompt %q took %s obligation %v", prompt, agenttools.OperationDataWrite, evidence)
		}
	}
}

// Control: reported context paired with an explicit send imperative keeps the obligation.
func TestCommunicationObligation_ReportedSpeechWithExplicitSendOrderKeepsObligation(t *testing.T) {
	const prompt = "They told me the meeting moved; email Zack the updated time."
	policy := communicationPolicy(prompt, firingCommunicationHead())
	if !policy.RequireCommunication {
		t.Fatalf("explicit send order after reported context lost RequireCommunication")
	}
	synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 2, nil, firingCommunicationHead())
	if evidence := requiredActionEvidenceForTurn(policy, synthesis); !containsString(evidence, string(agenttools.OperationDataWrite)) {
		t.Errorf("want %s obligation, got %v", agenttools.OperationDataWrite, evidence)
	}
}
