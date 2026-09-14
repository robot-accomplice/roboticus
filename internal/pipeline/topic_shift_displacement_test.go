package pipeline

import (
	"strings"
	"testing"
)

// A short message that diverges in topic from the pending action must NOT resume
// that stale action — it is a topic shift, not a continuation. The divergence
// decision is injected (the embedder-backed implementation is calibrated by
// soak); here we verify the wiring deterministically.
func TestContextualizeShortFollowup_TopicDivergenceDisplacesPendingAction(t *testing.T) {
	sess := newTestSession("s-topic-shift")
	sess.AddUserMessage("What's the weather at home in Springfield?")
	sess.AddAssistantMessage("I need to navigate to MeteoSwiss for the Springfield forecast. Please confirm if you would like me to proceed.", nil)

	diverges := func(content, pendingSubject string) bool { return true }
	expanded, correction := contextualizeShortFollowup(sess, "let's do the flight stuff", diverges)

	if correction {
		t.Fatal("a topic shift is not a correction")
	}
	if strings.Contains(expanded, "execute the resolved pending action now") {
		t.Fatalf("topic-divergent message must not resume the stale pending action: %q", expanded)
	}
	if strings.TrimSpace(expanded) != "let's do the flight stuff" {
		t.Fatalf("topic-divergent message should pass through unchanged, got %q", expanded)
	}
}

// A short on-topic confirmation must still resume the pending action when the
// divergence check says the topic did NOT shift (the conservative default).
func TestContextualizeShortFollowup_NonDivergentStillResumes(t *testing.T) {
	sess := newTestSession("s-on-topic")
	sess.AddUserMessage("What's the weather at home in Springfield?")
	sess.AddAssistantMessage("I need to navigate to MeteoSwiss for the Springfield forecast. Please confirm if you would like me to proceed.", nil)

	diverges := func(content, pendingSubject string) bool { return false }
	expanded, _ := contextualizeShortFollowup(sess, "Please do.", diverges)

	if !strings.Contains(expanded, "execute the resolved pending action now") {
		t.Fatalf("a non-divergent confirmation must resume the pending action: %q", expanded)
	}
}

// A nil divergence checker (no embedder available) must preserve the existing
// resume behavior — the gate fails safe toward continuation, never displacing
// blindly.
func TestContextualizeShortFollowup_NilDivergenceCheckerPreservesResume(t *testing.T) {
	sess := newTestSession("s-nil-checker")
	sess.AddUserMessage("What's the weather at home in Springfield?")
	sess.AddAssistantMessage("I need to navigate to MeteoSwiss for the Springfield forecast. Please confirm if you would like me to proceed.", nil)

	expanded, _ := contextualizeShortFollowup(sess, "Please do.", nil)
	if !strings.Contains(expanded, "execute the resolved pending action now") {
		t.Fatalf("nil checker must preserve resume behavior: %q", expanded)
	}
}
