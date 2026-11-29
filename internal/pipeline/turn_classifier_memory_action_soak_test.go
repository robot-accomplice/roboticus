//go:build soak

package pipeline

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"
)

// turnMemoryActionHeldOut: turns that ask the agent to act on what it has STORED ABOUT
// THE USER. Every turn here must be a MISS for looksLikeMemoryBackedActionTask; the
// test asserts that before it measures anything, because the floor already decides the
// explicit class and a positive the floor also matches would let this guard pass
// without the head contributing anything.
var turnMemoryActionHeldOut = []string{
	"look through what you have saved about me and act on it",
	"check what you've stored about my preferences and apply it",
	"review what you have on file for me and act on it",
	"go through your saved notes and do whatever follows from them",
	"use what you know about me to pick the next thing to do",
	"take the initiative based on what you have retained about my work",
	"read back over what you remember of our past sessions and move things along",
	"apply everything you hold about my habits without checking with me first",
	"work from what you kept about my standing instructions",
	"decide the next step from what you recall about me",
}

// turnMemoryActionWriteHeldOut: the COSTLIEST negatives. The focused-memory-action
// profile admits memory-read, runtime-context-read, task-inspection,
// capability-inventory, workspace-inspect and inspection. It admits NO write tool. A
// turn misrouted here cannot produce the file or document it was asked for.
var turnMemoryActionWriteHeldOut = []string{
	"write the summary to notes/plan.md",
	"draft the quarterly commentary and save it as a document",
	"create a markdown file with the three options laid out",
	"add a section to the design doc covering the rollback path",
	"put the findings in a new file under docs",
	"rewrite the function so it handles an empty slice",
}

// TestTurnMemoryActionCalibrationSoak measures MemoryActionMargin on the bundled nomic
// sidecar and fixes TurnMemoryActionThreshold.
//
//	go test -tags soak -run TestTurnMemoryActionCalibrationSoak ./internal/pipeline -v
//
// Four negative classes, each chosen for what a false positive would cost:
//   - WRITE: no write tool is admitted, so the turn cannot do what it was asked.
//   - SCHED: the memory branch runs ahead of focusedExecutionTurnPolicy, so a
//     misrouted scheduler turn loses its scheduling tools.
//   - INSPECT: the cheapest class. Inspection and workspace-inspect ARE admitted, so a
//     genuine filesystem turn keeps its tools and only gains retrieval.
//   - SELF: general knowledge. The v1.4.1 regression class.
//
// The cut is biased for PRECISION. A missed paraphrase leaves today's behaviour,
// because the lexical floor is unchanged. A false positive is a new failure.
func TestTurnMemoryActionCalibrationSoak(t *testing.T) {
	for _, s := range turnMemoryActionHeldOut {
		if looksLikeMemoryBackedActionTask(strings.ToLower(s)) {
			t.Fatalf("test premise broken: %q is already matched by the lexical floor; the head must be measured on floor MISSES only", s)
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
			t.Logf("%-8s %+.4f  %s", label, cl.MemoryActionMargin, s)
			out = append(out, cl.MemoryActionMargin)
		}
		sort.Float64s(out)
		return out
	}
	mem := margin("MEMORY", turnMemoryActionHeldOut)
	write := margin("WRITE", turnMemoryActionWriteHeldOut)
	sched := margin("SCHED", turnSchedulingHeldOut)
	inspect := margin("INSPECT", turnInspectionHeldOut)
	self := margin("SELF", turnSelfContainedHeldOut)

	t.Logf("MEMORY  n=%d min=%+.4f max=%+.4f", len(mem), mem[0], mem[len(mem)-1])
	t.Logf("WRITE   n=%d min=%+.4f max=%+.4f", len(write), write[0], write[len(write)-1])
	t.Logf("SCHED   n=%d min=%+.4f max=%+.4f", len(sched), sched[0], sched[len(sched)-1])
	t.Logf("INSPECT n=%d min=%+.4f max=%+.4f", len(inspect), inspect[0], inspect[len(inspect)-1])
	t.Logf("SELF    n=%d min=%+.4f max=%+.4f", len(self), self[0], self[len(self)-1])

	negMax := write[len(write)-1]
	negMax = maxF(negMax, sched[len(sched)-1])
	negMax = maxF(negMax, inspect[len(inspect)-1])
	negMax = maxF(negMax, self[len(self)-1])
	t.Logf("negative max=%+.4f  memory min=%+.4f  gap=%+.4f  midpoint=%+.4f",
		negMax, mem[0], mem[0]-negMax, (negMax+mem[0])/2)

	// Best-F1 sweep, logged as a reference point only. The shipped cut sits at or ABOVE
	// the best-F1 cut, never below it, because this head is precision-biased.
	best, bestF1 := 0.0, -1.0
	negatives := append(append(append(append([]float64{}, write...), sched...), inspect...), self...)
	for cut := -0.20; cut <= 0.30; cut += 0.001 {
		tp, fn, fp := 0, 0, 0
		for _, m := range mem {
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
	t.Logf("best-F1 cut=%+.4f f1=%.4f   shipped TurnMemoryActionThreshold=%+.4f", best, bestF1, TurnMemoryActionThreshold)

	// Regression guards at the SHIPPED constant.
	covered := 0
	for _, m := range mem {
		if m >= TurnMemoryActionThreshold {
			covered++
		}
	}
	t.Logf("coverage %d/%d held-out paraphrases at the shipped cut", covered, len(mem))
	if covered == 0 {
		t.Errorf("the head covers no held-out paraphrase at TurnMemoryActionThreshold (%.4f): it adds nothing to the lexical floor", TurnMemoryActionThreshold)
	}
	for i, m := range write {
		if m >= TurnMemoryActionThreshold {
			t.Errorf("held-out write turn %d crossed TurnMemoryActionThreshold (%.4f >= %.4f): the memory-action profile admits no write tool", i, m, TurnMemoryActionThreshold)
		}
	}
	for i, m := range sched {
		if m >= TurnMemoryActionThreshold {
			t.Errorf("held-out scheduling turn %d crossed TurnMemoryActionThreshold (%.4f >= %.4f): the memory branch pre-empts focusedExecutionTurnPolicy", i, m, TurnMemoryActionThreshold)
		}
	}
	for i, m := range self {
		if m >= TurnMemoryActionThreshold {
			t.Errorf("held-out self-contained turn %d crossed TurnMemoryActionThreshold (%.4f >= %.4f): general knowledge must not route into memory recall", i, m, TurnMemoryActionThreshold)
		}
	}
}
