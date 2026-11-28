//go:build soak

package pipeline

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestTurnContinuityCalibrationSoak measures ContinuityMargin on the bundled nomic
// sidecar and fixes TurnContinuityThreshold.
//
//	go test -tags soak -run TestTurnContinuityCalibrationSoak ./internal/pipeline -v
//
// KOP-428 P3 adds no corpus. It reuses the topic corpora, because the question the
// live-web inheritance head asks ("does this turn stay on the prior thread?") is the
// same question the retrieval decision asks. The reuse is the finding under test: if
// the margins do not separate, the reuse is wrong and P3 needs its own exemplars.
//
// Three classes:
//   - turnTopicContinuationHeldOut is the POSITIVE class. Every turn in it is a miss
//     for both lexical floor predicates, asserted below, so this guard measures only
//     what the head ADDS.
//   - turnTopicShiftHeldOut is the first negative. A shift that pulls prior context
//     answers the new subject with the old thread's evidence.
//   - turnSelfContainedHeldOut is the second and decisive negative. It is the
//     general-knowledge class of the v1.4.1 fidelity regression: routed into memory
//     recall, an empty store deflects with a false capability denial.
//
// The cut is biased for PRECISION. A missed continuation leaves today's behaviour,
// because the floor predicates are unchanged. A false positive is a new failure.
func TestTurnContinuityCalibrationSoak(t *testing.T) {
	// Premise. The positives must be floor misses, or the guard passes for the
	// wrong reason. taskNeedsEvidence is included because the task arm runs it in
	// the same disjunction as taskNeedsPriorContext.
	for _, s := range turnTopicContinuationHeldOut {
		lower := strings.ToLower(s)
		if taskNeedsPriorContext(lower) || taskNeedsEvidence(lower) || turnCarriesContinuityCue(lower) {
			t.Fatalf("test premise broken: %q is already matched by a lexical predicate; the head must be measured on floor MISSES only", s)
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
			t.Logf("%-12s %+.4f  %s", label, cl.ContinuityMargin, s)
			out = append(out, cl.ContinuityMargin)
		}
		sort.Float64s(out)
		return out
	}
	cont := margin("CONTINUATION", turnTopicContinuationHeldOut)
	shift := margin("SHIFT", turnTopicShiftHeldOut)
	self := margin("SELF", turnSelfContainedHeldOut)

	t.Logf("CONTINUATION n=%d min=%+.4f max=%+.4f", len(cont), cont[0], cont[len(cont)-1])
	t.Logf("SHIFT        n=%d min=%+.4f max=%+.4f", len(shift), shift[0], shift[len(shift)-1])
	t.Logf("SELF         n=%d min=%+.4f max=%+.4f", len(self), self[0], self[len(self)-1])

	negMax := maxF(shift[len(shift)-1], self[len(self)-1])
	t.Logf("negative max=%+.4f  continuation min=%+.4f  gap=%+.4f  midpoint=%+.4f",
		negMax, cont[0], cont[0]-negMax, (negMax+cont[0])/2)

	// Best-F1 sweep, logged as a reference point only. The shipped cut sits at or
	// above the best-F1 cut, never below it.
	best, bestF1 := 0.0, -1.0
	negatives := append(append([]float64{}, shift...), self...)
	for cut := -0.20; cut <= 0.30; cut += 0.001 {
		tp, fn, fp := 0, 0, 0
		for _, m := range cont {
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
	t.Logf("best-F1 cut=%+.4f f1=%.4f   shipped TurnContinuityThreshold=%+.4f", best, bestF1, TurnContinuityThreshold)

	// Regression guards at the SHIPPED constant.
	covered := 0
	for _, m := range cont {
		if m >= TurnContinuityThreshold {
			covered++
		}
	}
	t.Logf("coverage %d/%d held-out continuations at the shipped cut", covered, len(cont))
	if covered == 0 {
		t.Errorf("the head covers no held-out continuation at TurnContinuityThreshold (%.4f): it adds nothing to the lexical floor", TurnContinuityThreshold)
	}
	for i, m := range shift {
		if m >= TurnContinuityThreshold {
			t.Errorf("held-out topic shift %d crossed TurnContinuityThreshold (%.4f >= %.4f): the new subject would be answered with the old thread's evidence", i, m, TurnContinuityThreshold)
		}
	}
	for i, m := range self {
		if m >= TurnContinuityThreshold {
			t.Errorf("held-out self-contained turn %d crossed TurnContinuityThreshold (%.4f >= %.4f): this is the v1.4.1 false capability denial", i, m, TurnContinuityThreshold)
		}
	}
}
