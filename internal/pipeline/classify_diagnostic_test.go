package pipeline

import "testing"

// TestClassifyIntent_ShortDiagnosticQuestionNotConversational pins the #9 root fix: a
// short status/diagnostic question must classify as a question (so it gets introspection
// tools and no Conversation Mode status-suppression), not fall to the <50-char
// conversational default. A genuine short greeting still classifies conversational.
func TestClassifyIntent_ShortDiagnosticQuestionNotConversational(t *testing.T) {
	for _, q := range []string{"is anything broken?", "are you working?", "any errors?", "is everything ok?"} {
		if got := classifyIntent(q, TurnClassification{}); got == "conversational" {
			t.Errorf("short diagnostic question misrouted to conversational: %q -> %q", q, got)
		}
	}
	if got := classifyIntent("hey there", TurnClassification{}); got != "conversational" {
		t.Errorf("short greeting should stay conversational, got %q", got)
	}
}
