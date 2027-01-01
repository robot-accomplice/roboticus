package pipeline

import (
	"roboticus/internal/pipeline/classify"
	"strings"
	"testing"
)

// An explicit topic change must break live-info (web-read) inheritance, even when
// the turn opens with a correction-shaped cue. Regression for the cron tool being
// dropped because "Actually, let's move on to another subject: <cron question>"
// inherited the prior crypto/web-research routing.
func TestLooksLikeFreshExternalInfoContinuation_TopicChangeBreaksInheritance(t *testing.T) {
	topicChanges := []string{
		"Actually, let's move on to another subject: what can you tell me about the health of your cron jobs?",
		"let's move on to a different topic — your scheduled jobs",
		"On a different note, how are your cron jobs doing?",
		"Unrelated question: list your tasks",
	}
	for _, c := range topicChanges {
		if LooksLikeFreshExternalInfoContinuation(c) {
			t.Errorf("explicit topic change must NOT inherit prior live-info routing: %q", c)
		}
	}

	// Genuine corrections/continuations (no topic switch) must still be preserved.
	continuations := []string{
		"Actually, I meant Springfield, not Mayran",
		"no, I said Acme",
		"show me the sources you used",
	}
	for _, c := range continuations {
		if !LooksLikeFreshExternalInfoContinuation(c) {
			t.Errorf("genuine correction/continuation must still inherit: %q", c)
		}
	}
}

// A semantic topic-shift (embedding classifier margin recorded on the session at
// decomposition) must break live-info inheritance the same way the lexical
// markers do — paraphrase coverage beyond the magic-word list. The margin is
// injected directly here (deterministic); real semantic separation is validated
// by TestTurnTopicShiftCalibrationSoak against the pinned embedder.
func TestEffectiveTurnPolicyContent_SemanticTopicShiftBreaksInheritance(t *testing.T) {
	// Correction-shaped turn that the lexical lists read as a continuation.
	content := "Actually, that's settled — how is the backup rotation looking?"
	if !LooksLikeFreshExternalInfoContinuation(content) {
		t.Fatalf("precondition: %q must read as continuation lexically (starts with %q)", content, "actually, ")
	}

	sess := NewSession("test-semantic-topic-shift", "duncan", "Duncan")
	priorTurn := "what's the weather in Geneva right now?"
	sess.AddUserMessage(priorTurn)
	sess.AddAssistantMessage("It is 18C and clear in Geneva.", nil)
	sess.AddUserMessage(content)

	// Without a recorded topic-shift margin the prior live-info turn is inherited.
	if got := resolvedPolicyContent(sess, content, priorTurn); !strings.Contains(got, "Geneva") {
		t.Fatalf("without semantic margin the prior live-info turn must be inherited, got %q", got)
	}

	// With a topic-shift margin at/above threshold, inheritance breaks.
	sess.SetTurnClassificationMargins(0, classify.TurnTopicShiftThreshold)
	if got := resolvedPolicyContent(sess, content, priorTurn); got != content {
		t.Fatalf("semantic topic-shift must break inheritance, got %q", got)
	}

	// Below threshold, inheritance is preserved (advisory, precision-biased).
	sess.SetTurnClassificationMargins(0, classify.TurnTopicShiftThreshold/2)
	if got := resolvedPolicyContent(sess, content, priorTurn); !strings.Contains(got, "Geneva") {
		t.Fatalf("sub-threshold margin must not break inheritance, got %q", got)
	}
}
