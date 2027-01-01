//go:build soak

package classify

import (
	"context"
	"sort"
	"testing"
	"time"
)

// turnLiveWebConnectorHeldOut: account state held by a connector (mail, calendar, chat).
// These need a tool, but not the public web. A false live-web lean here sends a mail turn
// to the browser, the mirror of the KOP-402 inspection failure.
var turnLiveWebConnectorHeldOut = []string{
	"did the landlord reply to my message yet?",
	"what is on my calendar next tuesday?",
	"show me the draft I started this morning",
	"any unread mail from the accountant?",
	"read back the last message in the project channel",
}

// turnLiveWebSelfContainedHeldOut: answerable from the model's own knowledge. A false
// live-web lean here attaches a web-evidence obligation no answer can discharge.
var turnLiveWebSelfContainedHeldOut = []string{
	"explain how a certificate chain is validated",
	"write a short poem about rain",
	"what is the difference between TCP and UDP?",
	"summarize what we agreed a moment ago",
	"suggest three names for a reading group",
}

// turnLiveWebAcceptedMisses are held-out live-web turns the shipped threshold does NOT
// accept, recorded here so the shortfall is visible in source instead of hidden in a
// pass/fail count.
//
// The transit turn reads as scheduling to the embedder: "running on time" is the
// vocabulary of a recurring job, and the scheduling centroid is one of the competitors
// the live-web margin subtracts. The cost of the miss is bounded. The turn keeps the
// explicit-URL fast path, keeps request_tools, and falls back to today's behavior. The
// cost of lowering the cut to catch it is not bounded: at any threshold below +0.0183 a
// plain discussion turn takes a web-evidence obligation that no answer can discharge,
// which is the failure that stalled the 2026-08-12 scheduling turn.
//
// Do NOT clear this entry by adding a transit exemplar. These turns are held out. Fitting
// exemplars to them converts the set from evidence of generalization into a memorized
// answer key, and the next uncovered phrasing fails silently instead of loudly here.
var turnLiveWebAcceptedMisses = map[string]string{
	"are the trains out of Springfield running on time?": "reads as scheduling; 'running on time' is recurring-job vocabulary",
}

// TestTurnLiveWebCalibrationSoak fixes TurnLiveWebThreshold against the bundled nomic
// sidecar. The live-web head decides the web-read profile since KOP-428 removed the
// keyword list (IsFreshExternalInfoRequest), so both error directions are real: a missed
// live-web turn loses the web tools, and a false one puts a web-evidence obligation on a
// scheduler, connector or discussion turn.
//
// The classes OVERLAP on this set, so the threshold cannot satisfy both directions. It is
// cut for precision, per the project rule that a missed obligation leaves today's
// behavior while a false one stalls a turn that cannot discharge it. Every negative is
// rejected; turnLiveWebAcceptedMisses records what that costs in recall.
//
// Run from internal/pipeline:
//
//	roboticus models embedder-check --hold -- go test -tags soak -count=1 -run TestTurnLiveWebCalibrationSoak . -v
func TestTurnLiveWebCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	type scored struct {
		turn   string
		margin float64
	}
	margin := func(label string, turns []string) []scored {
		out := make([]scored, 0, len(turns))
		for _, s := range turns {
			cl := tc.Classify(ctx, s)
			if !cl.Classified {
				t.Fatalf("%s turn %q did not classify", label, s)
			}
			t.Logf("%-12s %+.4f  %s", label, cl.LiveWebMargin, s)
			out = append(out, scored{turn: s, margin: cl.LiveWebMargin})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].margin < out[j].margin })
		t.Logf("%-12s n=%d min=%+.4f max=%+.4f", label, len(out), out[0].margin, out[len(out)-1].margin)
		return out
	}
	web := margin("LIVE_WEB", turnLiveWebHeldOut)
	negatives := map[string][]scored{
		"scheduling": margin("SCHEDULING", append(append([]string{}, turnSchedulingHeldOut...), turnExplicitSchedulingHeldOut...)),
		"connector":  margin("CONNECTOR", turnLiveWebConnectorHeldOut),
		"self":       margin("SELF", turnLiveWebSelfContainedHeldOut),
		"discussion": margin("DISCUSSION", turnDiscussionHeldOut),
	}

	// Precision: NO negative may cross. This direction is absolute — a crossing turn takes
	// an obligation it cannot discharge.
	consequence := map[string]string{
		"scheduling": "a scheduler turn would route to the web",
		"connector":  "a mail or calendar turn would route to the web",
		"self":       "it would get a web-evidence obligation no answer can discharge",
		"discussion": "it would get a web-evidence obligation no answer can discharge",
	}
	negMax := scored{margin: -1}
	for label, xs := range negatives {
		for _, s := range xs {
			if s.margin > negMax.margin {
				negMax = s
			}
			if s.margin >= TurnLiveWebThreshold {
				t.Errorf("held-out %s turn crossed TurnLiveWebThreshold (%+.4f >= %.4f): %s\n  turn: %q",
					label, s.margin, TurnLiveWebThreshold, consequence[label], s.turn)
			}
		}
	}
	t.Logf("HEADROOM: largest non-web margin %+.4f is %+.4f below the cut (%q)",
		negMax.margin, TurnLiveWebThreshold-negMax.margin, negMax.turn)

	// Recall: every live-web turn must clear the cut UNLESS it is a recorded accepted miss.
	// A new miss is a real regression and fails here; a recorded miss that starts passing
	// also fails, so the record cannot go stale unnoticed.
	for _, s := range web {
		_, accepted := turnLiveWebAcceptedMisses[s.turn]
		switch {
		case s.margin < TurnLiveWebThreshold && !accepted:
			t.Errorf("held-out live-web turn fell below TurnLiveWebThreshold (%+.4f < %.4f): it would lose the web-read tools\n  turn: %q",
				s.margin, TurnLiveWebThreshold, s.turn)
		case s.margin >= TurnLiveWebThreshold && accepted:
			t.Errorf("live-web turn recorded in turnLiveWebAcceptedMisses now clears the cut (%+.4f >= %.4f): delete the entry\n  turn: %q",
				s.margin, TurnLiveWebThreshold, s.turn)
		}
	}
}
