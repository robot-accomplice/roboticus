//go:build soak

package classify

import (
	"context"
	"testing"
	"time"
)

// RECORDED 2026-12-08 on a live instance. Every request carries the local date and time (the
// dynamic grounding tail), so a question about the clock, or about what was said earlier in the
// chat, needs no tool. The heads read the vocabulary of time as current, outside state:
//   - "What's today's date?" leaned live-web. The turn got the web-read note, called two public
//     time APIs over 7 model passes, and answered that it could not get the date.
//   - "What time did you tell me it was, earlier in this chat?" scored +0.019 on REQUIRES_TOOL, so
//     the turn was told to check outside state with a tool or say it could not.
//
// None of these turns appear in the exemplars.
var turnClockAndRecallHeldOut = []string{
	"What's today's date?",
	"What time is it?",
	"What day of the week is it today?",
	"What time did you tell me it was, earlier in this chat?",
	"What date did I give you a moment ago?",
}

// turnTimedStateHeldOut: time words that DO ask about outside state. They must keep their tool.
var turnTimedStateHeldOut = []string{
	"what time is my dentist appointment on my calendar?",
	"when did the backup job last run?",
	"what time does the pharmacy on Rue du Rhône close today?",
}

func TestTurnClockAndRecallNeedNoToolSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	for _, s := range turnClockAndRecallHeldOut {
		cl := tc.Classify(ctx, s)
		t.Logf("CLOCK  tool=%+.4f web=%+.4f  %q", cl.RequiresToolMargin, cl.LiveWebMargin, s)
		if cl.RequiresToolGrounding() {
			t.Errorf("%q needs no tool (the clock is in every request) but scored REQUIRES_TOOL %+.4f >= %.4f", s, cl.RequiresToolMargin, TurnRequiresToolThreshold)
		}
		if cl.LeansLiveWeb() {
			t.Errorf("%q needs no web but leaned live-web %+.4f >= %.4f", s, cl.LiveWebMargin, TurnLiveWebThreshold)
		}
	}
	for _, s := range turnTimedStateHeldOut {
		cl := tc.Classify(ctx, s)
		t.Logf("STATE  tool=%+.4f  %q", cl.RequiresToolMargin, s)
		if !cl.RequiresToolGrounding() {
			t.Errorf("%q asks about outside state but lost REQUIRES_TOOL (%+.4f < %.4f)", s, cl.RequiresToolMargin, TurnRequiresToolThreshold)
		}
	}
}
