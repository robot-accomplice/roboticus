// Package comparisonview builds the dashboard Models page "Comparison" snapshot:
// per-model, per-intent measured quality grades from the exercise scorecard, with a
// count-weighted overall grade, evidence count, and average latency. It is
// measured-only — models without exercise evidence show no grade (uncalibrated
// cold-start priors were purged), so the surface never implies a grade that wasn't
// earned through the real pipeline.
package comparisonview

import (
	"context"
	"sort"

	"roboticus/internal/db"
	"roboticus/internal/modelbench"
)

// ReadComparison assembles the measured comparison from the exercise scorecard.
//
// candidates is the set of currently-routable "provider/model" keys (the router's
// targets). Any candidate without scorecard evidence is surfaced as an UNSCORED row
// (grade —, evidence 0) sorted last, so a newly-added/unbenchmarked model is always
// visible + carries the Exercise affordance — never hidden behind the catch-22 of
// "can't see it until it's benchmarked, can't benchmark it because it's not shown".
func ReadComparison(ctx context.Context, store *db.Store, candidates []string) map[string]any {
	if store == nil {
		return map[string]any{"models": []any{}, "intents": []any{}, "measured_only": true}
	}
	entries := db.ExerciseScorecard(ctx, store)
	evidence := db.ExerciseEvidenceCountByModel(ctx, store)

	type axis struct {
		quality float64
		latency int64
		count   int
	}
	type agg struct {
		intents map[string]axis
		qSum    float64
		qW      int
		latSum  int64
		latW    int
	}
	byModel := map[string]*agg{}
	intentSet := map[string]bool{}
	for _, e := range entries {
		intentSet[e.IntentClass] = true
		m := byModel[e.Model]
		if m == nil {
			m = &agg{intents: map[string]axis{}}
			byModel[e.Model] = m
		}
		m.intents[e.IntentClass] = axis{e.AvgQuality, e.AvgLatencyMs, e.Count}
		m.qSum += e.AvgQuality * float64(e.Count)
		m.qW += e.Count
		m.latSum += e.AvgLatencyMs * int64(e.Count)
		m.latW += e.Count
	}

	intents := make([]string, 0, len(intentSet))
	for k := range intentSet {
		intents = append(intents, k)
	}
	sort.Strings(intents)

	models := make([]map[string]any, 0, len(byModel))
	bestModel, bestQ := "", -1.0
	for name, m := range byModel {
		avgQ := 0.0
		if m.qW > 0 {
			avgQ = m.qSum / float64(m.qW)
		}
		var avgLat int64
		if m.latW > 0 {
			avgLat = m.latSum / int64(m.latW)
		}
		ev := evidence[name]
		axes := make([]map[string]any, 0, len(intents))
		for _, in := range intents {
			if a, ok := m.intents[in]; ok {
				axes = append(axes, map[string]any{"intent": in, "quality": a.quality, "grade": modelbench.QualitativeGradeFromFraction(a.quality), "count": a.count})
			} else {
				axes = append(axes, map[string]any{"intent": in, "grade": nil})
			}
		}
		models = append(models, map[string]any{
			"model":          name,
			"avg_quality":    avgQ,
			"grade":          modelbench.QualitativeGradeFromFraction(avgQ),
			"evidence":       ev,
			"avg_latency_ms": avgLat,
			"axes":           axes,
		})
		if ev > 0 && avgQ > bestQ {
			bestQ, bestModel = avgQ, name
		}
	}
	sort.Slice(models, func(i, j int) bool {
		return models[i]["avg_quality"].(float64) > models[j]["avg_quality"].(float64)
	})
	for _, mm := range models {
		mm["recommended"] = bestModel != "" && mm["model"] == bestModel
	}

	// Pass through the routable candidate keys so the frontend can list any without a
	// measured row as "not yet measured" (visible + exercisable), instead of deriving a
	// narrower set that misses newly-added models (e.g. the bundled local chat host).
	return map[string]any{"models": models, "intents": intents, "measured_only": true, "candidates": candidates}
}
