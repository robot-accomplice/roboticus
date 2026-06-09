//go:build soak

package pipeline

import (
	"context"
	"sort"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// Held-out, lexically-distinct-from-exemplars turns. Calibrates the REQUIRES_TOOL
//
//	threshold against the pinned local embedder. Run: go test -tags soak \
//	  -run TestTurnClassifierCalibrationSoak ./internal/pipeline -v
var turnRequiresToolHeldOut = []string{
	"is the overnight backup task still on schedule?",
	"pull up my account's token holdings",
	"how many photos are sitting in the inbox folder?",
	"kick off the vulnerability scan immediately",
	"did the newsletter dispatcher fire this morning?",
	"fetch today's exchange rate for the franc",
	"show me which background workers are alive right now",
	"what's left in the treasury wallet at the moment?",
	"check whether the indexer finished its last run",
	"open the settings file and read the log level",
}

var turnSelfContainedHeldOut = []string{
	"describe the lifecycle of a butterfly",
	"compose a limerick about debugging",
	"which is larger, a kilometer or a mile?",
	"what's your opinion on tabs versus spaces?",
	"recap the plan we agreed on a minute ago",
	"how does a bloom filter work?",
	"suggest a name for a coffee shop",
	"what is the past tense of the verb run?",
	"give me a metaphor for recursion",
	"why do leaves change color in autumn?",
}

func TestTurnClassifierCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); run `roboticus models provision-embedder`", err)
	}
	tc := NewTurnClassifier(ec)

	margin := func(turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			out = append(out, tc.Classify(ctx, s).RequiresToolMargin)
		}
		sort.Float64s(out)
		return out
	}
	tool := margin(turnRequiresToolHeldOut)
	self := margin(turnSelfContainedHeldOut)

	stat := func(label string, xs []float64) (min, mean, max float64) {
		min, max = xs[0], xs[len(xs)-1]
		var sum float64
		for _, x := range xs {
			sum += x
		}
		mean = sum / float64(len(xs))
		t.Logf("%-14s n=%d  min=%+.4f  mean=%+.4f  max=%+.4f", label, len(xs), min, mean, max)
		return
	}
	toolMin, _, _ := stat("REQUIRES_TOOL", tool)
	_, _, selfMax := stat("SELF_CONTAINED", self)

	// Recommended threshold: best-F1 sweep over candidate cut points.
	best, bestF1 := 0.0, -1.0
	for c := -0.10; c <= 0.20; c += 0.005 {
		tp, fp, fn := 0, 0, 0
		for _, m := range tool {
			if m >= c {
				tp++
			} else {
				fn++
			}
		}
		for _, m := range self {
			if m >= c {
				fp++
			}
		}
		if tp == 0 {
			continue
		}
		prec := float64(tp) / float64(tp+fp)
		rec := float64(tp) / float64(tp+fn)
		f1 := 2 * prec * rec / (prec + rec)
		if f1 > bestF1 {
			bestF1, best = f1, c
		}
	}
	gapMid := (toolMin + selfMax) / 2
	t.Logf("SEPARATION: tool.min=%+.4f self.max=%+.4f  gap=%+.4f", toolMin, selfMax, toolMin-selfMax)
	t.Logf("RECOMMEND TurnRequiresToolThreshold: best-F1=%+.4f (F1=%.2f)  gap-mid=%+.4f", best, bestF1, gapMid)
	if toolMin <= selfMax {
		t.Logf("WARNING: classes overlap on held-out set (tool.min <= self.max); threshold will trade precision/recall — review exemplars")
	}
}
