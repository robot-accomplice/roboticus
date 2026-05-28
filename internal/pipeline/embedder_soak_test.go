//go:build soak

// Embedder A/B behavior soak. Excluded from default `go test ./...` (CI) by the
// `soak` build tag; run manually pre-push with a local Ollama up:
//
//	go test -tags soak ./internal/pipeline -run TestGuardEmbedderSoak -v
//
// It measures how much the behavioral-correction guards' paraphrase recall
// improves on a real semantic embedder vs the deterministic n-gram fallback,
// and sweeps each category's threshold to recommend an F1-optimal value. The
// corpus (testdata/guard_embedder_soak_corpus.json) is held out from the
// exemplars in semantic_classifier.go so the comparison measures generalization,
// not memorization. If Ollama is unreachable the test skips (provision with
// `roboticus models provision-embedder`).
package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"testing"
	"time"

	"roboticus/internal/llm"
)

type guardSoakCase struct {
	Text   string `json:"text"`
	Expect string `json:"expect"` // a guard category name, or "clean"
}

type guardSoakCorpus struct {
	Cases []guardSoakCase `json:"cases"`
}

type guardCatStats struct {
	tp, fp, fn int
}

func (s guardCatStats) precision() float64 {
	if s.tp+s.fp == 0 {
		return 0
	}
	return float64(s.tp) / float64(s.tp+s.fp)
}

func (s guardCatStats) recall() float64 {
	if s.tp+s.fn == 0 {
		return 0
	}
	return float64(s.tp) / float64(s.tp+s.fn)
}

func loadGuardSoakCorpus(t *testing.T) guardSoakCorpus {
	t.Helper()
	raw, err := os.ReadFile("testdata/guard_embedder_soak_corpus.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var c guardSoakCorpus
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("parse corpus: %v", err)
	}
	if len(c.Cases) == 0 {
		t.Fatal("corpus is empty")
	}
	return c
}

// scoreGuardArm returns scores[caseIndex][category] for every case under one embedder.
func scoreGuardArm(ctx context.Context, ec *llm.EmbeddingClient, cases []guardSoakCase) []map[string]float64 {
	cls := NewGuardSemanticClassifier(ec)
	out := make([]map[string]float64, len(cases))
	for i, c := range cases {
		out[i] = cls.Scores(ctx, c.Text)
	}
	return out
}

// guardStatsAt tallies TP/FP/FN per category at the given per-category thresholds.
func guardStatsAt(cases []guardSoakCase, scores []map[string]float64, thresholds map[string]float64) map[string]guardCatStats {
	stats := map[string]guardCatStats{}
	for i, c := range cases {
		for _, cat := range guardExemplars {
			fired := scores[i][cat.Name] >= thresholds[cat.Name]
			expected := c.Expect == cat.Name
			st := stats[cat.Name]
			switch {
			case fired && expected:
				st.tp++
			case fired && !expected:
				st.fp++
			case !fired && expected:
				st.fn++
			}
			stats[cat.Name] = st
		}
	}
	return stats
}

func configuredGuardThresholds() map[string]float64 {
	th := map[string]float64{}
	for _, cat := range guardExemplars {
		th[cat.Name] = cat.Threshold
	}
	return th
}

func guardOverallRecall(stats map[string]guardCatStats) float64 {
	var tp, fn int
	for _, s := range stats {
		tp += s.tp
		fn += s.fn
	}
	if tp+fn == 0 {
		return 0
	}
	return float64(tp) / float64(tp+fn)
}

// bestGuardThreshold sweeps a category's threshold and returns the F1-maximizing
// value with its precision/recall, so the operator can retune the hardcoded
// guard thresholds from evidence.
func bestGuardThreshold(catName string, cases []guardSoakCase, scores []map[string]float64) (thr, prec, rec, f1 float64) {
	for cand := 0.40; cand <= 0.901; cand += 0.025 {
		st := guardStatsAt(cases, scores, map[string]float64{catName: cand})[catName]
		p, r := st.precision(), st.recall()
		var f float64
		if p+r > 0 {
			f = 2 * p * r / (p + r)
		}
		if f > f1 {
			thr, prec, rec, f1 = cand, p, r, f
		}
	}
	return
}

func TestGuardEmbedderSoak(t *testing.T) {
	corpus := loadGuardSoakCorpus(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Semantic arm uses the bundled local Ollama embedder. Skip the whole soak
	// when it is unreachable — there is no semantic tier to compare against.
	semanticEC := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := semanticEC.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); run `roboticus models provision-embedder`", err)
	}
	ngramEC := llm.NewEmbeddingClient(nil)

	semanticScores := scoreGuardArm(ctx, semanticEC, corpus.Cases)
	ngramScores := scoreGuardArm(ctx, ngramEC, corpus.Cases)

	thresholds := configuredGuardThresholds()
	semanticStats := guardStatsAt(corpus.Cases, semanticScores, thresholds)
	ngramStats := guardStatsAt(corpus.Cases, ngramScores, thresholds)

	cats := make([]string, 0, len(guardExemplars))
	for _, c := range guardExemplars {
		cats = append(cats, c.Name)
	}
	sort.Strings(cats)

	t.Logf("guard-accuracy A/B over %d cases (precision/recall at configured thresholds)", len(corpus.Cases))
	t.Logf("%-24s %-6s | %-13s | %-13s | %s", "CATEGORY", "thr", "semantic P/R", "ngram P/R", "recommend thr (F1)")
	for _, cat := range cats {
		ss, ns := semanticStats[cat], ngramStats[cat]
		recThr, recP, recR, recF1 := bestGuardThreshold(cat, corpus.Cases, semanticScores)
		t.Logf("%-24s %-6.2f | %.2f / %.2f   | %.2f / %.2f   | %.3f (P%.2f R%.2f F1%.2f)",
			cat, thresholds[cat], ss.precision(), ss.recall(), ns.precision(), ns.recall(), recThr, recP, recR, recF1)
	}

	semRecall := guardOverallRecall(semanticStats)
	ngrRecall := guardOverallRecall(ngramStats)
	t.Logf("overall paraphrase recall — semantic: %.3f  n-gram: %.3f  delta: %+.3f", semRecall, ngrRecall, semRecall-ngrRecall)

	// The embedder must earn its keep: on a held-out paraphrase corpus the
	// semantic tier must recall at least as many true guard hits as the n-gram
	// floor. If it does not, the semantic correction layer is not delivering the
	// generalization that justifies depending on a real embedder.
	if semRecall < ngrRecall {
		t.Fatalf("semantic recall %.3f < n-gram recall %.3f — embedder is not improving paraphrase recall", semRecall, ngrRecall)
	}
}
