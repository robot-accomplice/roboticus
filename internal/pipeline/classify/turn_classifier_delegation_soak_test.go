//go:build soak

package classify

import (
	"context"
	"sort"
	"testing"
	"time"
)

// Held-out turns that belong on the focused-delegation surface. EVERY turn here must be
// a MISS for looksLikeSubagentDelegationTask; the test asserts that before it measures
// anything. The floor already decides the explicit class, so a positive the floor also
// matches would let this guard pass without the head contributing anything.
//
// The class is mood-blind: orders and roster questions sit together, because both need
// the orchestration tools present.
var turnDelegationHeldOut = []string{
	"break this into parts and give each part to a separate helper",
	"who do you have available to take some of this work?",
	"put a couple of your workers on this and report back",
	"I want three of these running at once, not one after the other",
	"hand the boring half to an assistant and keep the rest",
	"what is on your roster right now?",
	"fan this out so it finishes sooner",
	"how are the helpers you started earlier getting on?",
	"assign the two halves to different workers",
	"can you get extra hands on this job?",
}

// Held-out turns that SMELL like delegation and must execute directly. These are the
// costliest false positives: the focused-delegation profile is exclusive, so a turn
// misrouted here loses web read, filesystem and authoring. The delegation branch also
// sits ahead of the web-read and authoring branches in focusedTurnPolicy, so nothing
// downstream recovers the loss.
var turnDelegationAdjacentHeldOut = []string{
	"produce a thirty page market study with sources",
	"read every file in the directory and summarize the findings",
	"write the board paper and save it as a document",
	"gather the latest figures and build me a comparison table",
	"go through the archive and pull out the contract terms",
	"my colleague was supposed to hand this over, chase it up",
	"the team lead distributes the tickets each morning",
	"describe how work queues share load between machines",
	"handle this one on your own, do not involve anyone else",
	"collect the quarterly numbers and draft the commentary",
}

// TestTurnDelegationCalibrationSoak measures DelegationMargin on the bundled nomic
// sidecar and fixes TurnDelegationThreshold.
//
//	go test -tags soak -run TestTurnDelegationCalibrationSoak ./internal/pipeline -v
//
// The cut is biased for PRECISION, which is the opposite of a rescue head. The lexical
// floor owns recall on the explicit class, so a miss here costs only a paraphrase. A
// false positive strips a heavy research turn of its web, file and authoring tools.
func TestTurnDelegationCalibrationSoak(t *testing.T) {
	// The head must be measured on what it ADDS. A positive the lexical floor also
	// matches never reaches the head in production.
	for _, s := range turnDelegationHeldOut {
		if looksLikeSubagentDelegationTask(s) {
			t.Fatalf("held-out positive %q is matched by the lexical floor: this guard would pass without the head", s)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	margin := func(label string, turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			cl := tc.Classify(ctx, s)
			if !cl.Classified {
				t.Fatalf("%s turn %q did not classify", label, s)
			}
			t.Logf("%-8s %+.4f  %s", label, cl.DelegationMargin, s)
			out = append(out, cl.DelegationMargin)
		}
		sort.Float64s(out)
		return out
	}
	deleg := margin("DELEGATE", turnDelegationHeldOut)
	adjacent := margin("ADJACENT", turnDelegationAdjacentHeldOut)
	web := margin("WEB", turnLiveWebHeldOut)
	self := margin("SELF", turnSelfContainedHeldOut)

	t.Logf("DELEGATE n=%d min=%+.4f max=%+.4f", len(deleg), deleg[0], deleg[len(deleg)-1])
	t.Logf("ADJACENT n=%d min=%+.4f max=%+.4f", len(adjacent), adjacent[0], adjacent[len(adjacent)-1])
	t.Logf("WEB      n=%d min=%+.4f max=%+.4f", len(web), web[0], web[len(web)-1])
	t.Logf("SELF     n=%d min=%+.4f max=%+.4f", len(self), self[0], self[len(self)-1])

	negMax := adjacent[len(adjacent)-1]
	negMax = maxF(negMax, web[len(web)-1])
	negMax = maxF(negMax, self[len(self)-1])
	t.Logf("negative max=%+.4f  delegate min=%+.4f  gap=%+.4f  midpoint=%+.4f",
		negMax, deleg[0], deleg[0]-negMax, (negMax+deleg[0])/2)

	// Best-F1 sweep, logged as a reference point only. The shipped cut sits at or ABOVE
	// the best-F1 cut, never below it, because this head is precision-biased.
	best, bestF1 := 0.0, -1.0
	negatives := append(append(append([]float64{}, adjacent...), web...), self...)
	for cut := -0.10; cut <= 0.20; cut += 0.001 {
		tp, fn, fp := 0, 0, 0
		for _, m := range deleg {
			if m >= cut {
				tp++
			} else {
				fn++
			}
		}
		for _, m := range negatives {
			if m >= cut {
				fp++
			}
		}
		if tp == 0 {
			continue
		}
		precision := float64(tp) / float64(tp+fp)
		recall := float64(tp) / float64(tp+fn)
		f1 := 2 * precision * recall / (precision + recall)
		if f1 > bestF1 {
			best, bestF1 = cut, f1
		}
	}
	t.Logf("best-F1 cut=%+.4f f1=%.4f   shipped TurnDelegationThreshold=%+.4f", best, bestF1, TurnDelegationThreshold)

	// Regression guards at the SHIPPED constant.
	//
	// The positive guard is a FLOOR on coverage, not a demand that every paraphrase
	// pass. The classes overlap (see TurnDelegationThreshold), so the cut sits above
	// the whole negative class and admits a minority of the positives on purpose. What
	// must not regress is that the head still ADDS something: a change that makes it
	// inert is indistinguishable from deleting it, and must fail here.
	const minDelegationCoverage = 4
	covered := 0
	for _, m := range deleg {
		if m >= TurnDelegationThreshold {
			covered++
		}
	}
	t.Logf("coverage %d/%d held-out paraphrases at TurnDelegationThreshold=%+.4f", covered, len(deleg), TurnDelegationThreshold)
	if covered < minDelegationCoverage {
		t.Errorf("head covers %d of %d held-out paraphrases, want at least %d: the extension has gone inert and the lexical floor is doing all the work", covered, len(deleg), minDelegationCoverage)
	}
	for i, m := range adjacent {
		if m >= TurnDelegationThreshold {
			t.Errorf("held-out delegation-adjacent turn %d crossed TurnDelegationThreshold (%.4f >= %.4f): the exclusive profile strips its web, file and authoring tools", i, m, TurnDelegationThreshold)
		}
	}
	for i, m := range web {
		if m >= TurnDelegationThreshold {
			t.Errorf("held-out live-web turn %d crossed TurnDelegationThreshold (%.4f >= %.4f): the delegation branch runs ahead of the web-read branch, so the turn loses web read", i, m, TurnDelegationThreshold)
		}
	}
	for i, m := range self {
		if m >= TurnDelegationThreshold {
			t.Errorf("held-out self-contained turn %d crossed TurnDelegationThreshold (%.4f >= %.4f): the head fires on any imperative", i, m, TurnDelegationThreshold)
		}
	}
}
