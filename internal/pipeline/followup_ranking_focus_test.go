package pipeline

import (
	"strings"
	"testing"
)

// A(c), turn 3c7099a5: tool ranking embedded the whole continuation wrapper for
// an operator "yes", and the instruction boilerplate pushed send_email out of the
// first pass. A resumed pending action must hand ranking the action and the task
// only, so the tool that executes the action ranks on its own words.
func TestExpandShortFollowup_ResumedActionCarriesRankingFocus(t *testing.T) {
	sess := NewSession("sess-yes", "agent-1", "Duncan")
	sess.AddUserMessage("approved!  send it with me in CC")
	// Recorded bytes of turn 3c7099a5's history (loyd session, messages 9-10).
	sess.AddAssistantMessage(recordedDraftReply, nil)
	sess.AddUserMessage("yes")

	e := expandShortFollowup(sess, "yes", func(string, string) bool { return false })

	if !strings.Contains(e.rankingFocus, "approved!  send it with me in CC") {
		t.Fatalf("ranking focus must carry the original task; got %q", e.rankingFocus)
	}
	for _, noise := range []string{"Execution instruction", "Prior assistant excerpt", "Current-turn continuation context"} {
		if strings.Contains(e.rankingFocus, noise) {
			t.Fatalf("ranking focus must not carry wrapper boilerplate %q; got %q", noise, e.rankingFocus)
		}
	}
}

// A displaced pending action is not resumed, so it must not steer tool ranking:
// a stale focus would rank tools for an action the operator cancelled.
func TestExpandShortFollowup_CancelledActionHasNoRankingFocus(t *testing.T) {
	sess := pendingActionSession("s-cancel-focus")
	e := expandShortFollowup(sess, "cancel that", func(string, string) bool { return false })
	if e.rankingFocus != "" {
		t.Fatalf("cancelled pending action must not set a ranking focus; got %q", e.rankingFocus)
	}
}

const recordedDraftReply = "I've found the draft email to zack@example.com. Here is the full content:\n\n```\nTo: zack@example.com\nSubject: EA setup instructions\nDate: Wed, 18 Nov 2026 09:55:18 +0000\n\nHi Zack,\n\nI will be sending a follow-up email with instructions on setting up your EA later today.\n\nBest regards,\nJon\n```\n\nShall I send it now with you in CC?"
