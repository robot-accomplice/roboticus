package tasksynth

import (
	"roboticus/internal/pipeline/classify"
	"testing"
)

// TestClassifyIntent_ShortDiagnosticQuestionNotConversational pins the #9 root fix: a
// short status/diagnostic question must classify as a question (so it gets introspection
// tools and no Conversation Mode status-suppression), not as conversational. Only the
// social head makes a turn conversational; a short question the head does not call
// social must never be.
func TestClassifyIntent_ShortDiagnosticQuestionNotConversational(t *testing.T) {
	for _, q := range []string{"is anything broken?", "are you working?", "any errors?", "is everything ok?"} {
		if got := classifyIntent(q, questionLeaningTurn); got != "question" {
			t.Errorf("short diagnostic question misrouted: %q -> %q", q, got)
		}
		if got := classifyIntent(q, classify.TurnClassification{}); got == "conversational" {
			t.Errorf("an abstaining head must not make %q conversational", q)
		}
	}
	if got := classifyIntent("hey there", socialLeaningTurn); got != "conversational" {
		t.Errorf("short greeting the social head decides should be conversational, got %q", got)
	}
}
