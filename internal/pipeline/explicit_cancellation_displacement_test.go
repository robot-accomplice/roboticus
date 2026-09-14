package pipeline

import (
	"strings"
	"testing"
)

// pendingActionSession seeds a session whose last assistant reply proposes a
// concrete next action, so PendingActionArtifact() is non-nil and the
// displacement gate is live.
func pendingActionSession(id string) *Session {
	sess := newTestSession(id)
	sess.AddUserMessage("What's the weather at home in Springfield?")
	sess.AddAssistantMessage("I need to navigate to MeteoSwiss for the Springfield forecast. Please confirm if you would like me to proceed.", nil)
	return sess
}

// An explicit cancellation must neutralize the pending action even when the
// topic has NOT diverged. WHY this matters: today displacement is decided only
// by topic-similarity margin, so an on-topic "cancel that" returns false from
// the topic checker and the stale pending action survives — it merely fails to
// auto-resume. A user who says "cancel" expects the action gone, not lurking to
// resume on the next bare confirmation. If the cancellation speech-act path is
// removed, the topic checker returns false here and this test fails RED.
func TestContextualizeShortFollowup_ExplicitCancellationDisplacesOnTopic(t *testing.T) {
	cases := []string{
		"cancel that",
		"stop",
		"never mind",
		"don't do that",
		"forget it",
	}
	// topic has NOT shifted: the only thing that can displace is the explicit
	// cancellation speech act.
	noDivergence := func(content, pendingSubject string) bool { return false }
	for _, msg := range cases {
		sess := pendingActionSession("s-cancel-" + msg)
		expanded, correction := contextualizeShortFollowup(sess, msg, noDivergence)
		if correction {
			t.Errorf("%q: an explicit cancellation is not a correction turn", msg)
		}
		if strings.Contains(expanded, "execute the resolved pending action now") {
			t.Errorf("%q: explicit cancellation must displace the pending action, got resume injection: %q", msg, expanded)
		}
		if strings.TrimSpace(expanded) != msg {
			t.Errorf("%q: displaced cancellation should pass through as a fresh turn, got %q", msg, expanded)
		}
	}
}

// An explicit cancellation must displace even when no embedder is available
// (nil topic checker). WHY: cancellation detection is a deterministic lexical
// speech act, not a semantic similarity judgement, so it cannot depend on the
// optional embedder being present. Without the speech-act path, the nil checker
// falls through to the resume branch and this fails RED.
func TestContextualizeShortFollowup_ExplicitCancellationDisplacesWithNilChecker(t *testing.T) {
	sess := pendingActionSession("s-cancel-nil")
	expanded, _ := contextualizeShortFollowup(sess, "cancel that", nil)
	if strings.Contains(expanded, "execute the resolved pending action now") {
		t.Fatalf("explicit cancellation must displace even without an embedder: %q", expanded)
	}
	if strings.TrimSpace(expanded) != "cancel that" {
		t.Fatalf("displaced cancellation should pass through as a fresh turn, got %q", expanded)
	}
}

// An explicit redirection ("do X instead") is a cancellation of the pending
// action plus a new directive — it must displace the pending action so the new
// directive is not contaminated by a stale auto-resume.
func TestContextualizeShortFollowup_ExplicitRedirectionDisplaces(t *testing.T) {
	sess := pendingActionSession("s-redirect")
	noDivergence := func(content, pendingSubject string) bool { return false }
	expanded, _ := contextualizeShortFollowup(sess, "check the air quality instead", noDivergence)
	if strings.Contains(expanded, "execute the resolved pending action now") {
		t.Fatalf("explicit redirection must displace the pending action: %q", expanded)
	}
}

// PRECISION GUARD. isExplicitCancellation must distinguish a cancellation speech
// act from a continuation that merely CONTAINS a lexicon word. WHY this matters:
// the cancellation path clears the pending action entirely, so a false positive
// silently drops live work. "stop at the third file" refines HOW to run the
// pending action — the marker "stop" must GOVERN the utterance to count, not just
// open it. If the detector regresses to a bare prefix match (the loose
// isClearlyNegativeContinuation behavior), the trailing-object case flips to true
// and this fails RED.
func TestIsExplicitCancellation_PrecisionAndCoverage(t *testing.T) {
	cancellations := []string{
		"cancel", "stop", "never mind", "cancel that", "stop that",
		"don't do that", "forget it", "scratch that",
		"check the air quality instead", "do the flight check instead",
	}
	for _, msg := range cancellations {
		if !isExplicitCancellation(msg) {
			t.Errorf("expected %q to read as an explicit cancellation/redirection", msg)
		}
	}

	continuations := []string{
		// Lexicon word opens the utterance but governs an in-task object, not a
		// cancellation of the pending action.
		"stop at the third file",
		"cancel the third subscription",
		// No cancellation marker at all.
		"continue with the next file",
		"yes please proceed",
		"check the second directory",
	}
	for _, msg := range continuations {
		if isExplicitCancellation(msg) {
			t.Errorf("expected %q to NOT read as a cancellation (it refines/continues the task)", msg)
		}
	}
}
