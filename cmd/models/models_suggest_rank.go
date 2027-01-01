// Code organization: part of package models, split from models_suggest.go
// (~500-line file cap, ~120-line function cap).

package models

import (
	"fmt"
	"sort"

	"roboticus/internal/db"
)

// Composite-score weights for the recommender. Named because they are the
// policy: an unmeasured model has no fabricated cold-start prior advantage,
// locality is a hard tier in suggestLess, and cost only breaks ties within a
// locality tier.
const (
	unknownQualityScore = 0.30
	localityBonus       = 0.15
	maxCostPenalty      = 0.20
	// recommendedChainLength is the primary plus five fallbacks: long enough to
	// survive a provider outage, short enough to read at a glance.
	recommendedChainLength = 6
)

// measuredQualityInfo summarizes real persisted exercise scorecard evidence for
// one model. Cold-start priors are intentionally excluded so recommendations
// match the measured-only policy used by `models list`.
type measuredQualityInfo struct {
	known        bool
	avgQuality   float64
	observations int
	bestIntent   string
	bestQuality  float64
	worstIntent  string
	worstQuality float64
}

// modelEntry is one discovered model and the inputs to its ranking.
type modelEntry struct {
	name     string
	local    bool
	costRate float64
	measured measuredQualityInfo
	score    float64 // composite ranking score
}

// aggregateMeasuredQuality rolls up per-(model, intent) exercise scorecard rows
// into per-model weighted quality summaries. Rows with Count <= 0 are ignored.
func aggregateMeasuredQuality(entries []db.ExerciseScorecardEntry) map[string]measuredQualityInfo {
	type acc struct {
		weightedSum  float64
		observations int
		bestIntent   string
		bestQuality  float64
		worstIntent  string
		worstQuality float64
		hasIntent    bool
	}
	byModel := make(map[string]*acc)
	for _, e := range entries {
		if e.Model == "" || e.Count <= 0 {
			continue
		}
		a, ok := byModel[e.Model]
		if !ok {
			a = &acc{}
			byModel[e.Model] = a
		}
		a.weightedSum += e.AvgQuality * float64(e.Count)
		a.observations += e.Count
		if !a.hasIntent || e.AvgQuality > a.bestQuality || (e.AvgQuality == a.bestQuality && e.IntentClass < a.bestIntent) {
			a.bestIntent = e.IntentClass
			a.bestQuality = e.AvgQuality
		}
		if !a.hasIntent || e.AvgQuality < a.worstQuality || (e.AvgQuality == a.worstQuality && e.IntentClass < a.worstIntent) {
			a.worstIntent = e.IntentClass
			a.worstQuality = e.AvgQuality
		}
		a.hasIntent = true
	}
	out := make(map[string]measuredQualityInfo, len(byModel))
	for model, a := range byModel {
		if a.observations <= 0 {
			continue
		}
		out[model] = measuredQualityInfo{
			known:        true,
			avgQuality:   a.weightedSum / float64(a.observations),
			observations: a.observations,
			bestIntent:   a.bestIntent,
			bestQuality:  a.bestQuality,
			worstIntent:  a.worstIntent,
			worstQuality: a.worstQuality,
		}
	}
	return out
}

// hasMeasuredModels reports whether at least one discovered model has real
// persisted exercise scorecard evidence.
func hasMeasuredModels(entries []modelEntry) bool {
	for _, m := range entries {
		if m.measured.known {
			return true
		}
	}
	return false
}

// unmeasuredExerciseAdvice returns operator guidance when no discovered model
// has measured exercise evidence yet.
func unmeasuredExerciseAdvice(ranked []modelEntry) string {
	for _, m := range ranked {
		if m.local {
			return fmt.Sprintf("No discovered models are measured yet. Run 'roboticus models exercise %s' before applying a chain.", m.name)
		}
	}
	return "No discovered models are measured yet. Run 'roboticus models exercise' before applying a chain."
}

// scoreAndRankModels computes each model's composite score and orders the slice
// in place: measured quality (or unknownQualityScore when unmeasured), plus a
// locality bonus, minus a cost penalty normalized against the most expensive
// model discovered. Pure — no config, no terminal, no I/O — so the policy this
// encodes is testable on its own.
func scoreAndRankModels(available []modelEntry) []modelEntry {
	maxCost := 0.0
	for _, m := range available {
		if m.costRate > maxCost {
			maxCost = m.costRate
		}
	}
	for i := range available {
		m := &available[i]
		if m.measured.known {
			m.score = m.measured.avgQuality
		} else {
			m.score = unknownQualityScore
		}
		if m.local {
			m.score += localityBonus
		}
		if maxCost > 0 && m.costRate > 0 {
			m.score -= (m.costRate / maxCost) * maxCostPenalty
		}
	}
	sort.Slice(available, func(i, j int) bool {
		return suggestLess(available[i].local, available[j].local, available[i].score, available[j].score, available[i].name, available[j].name)
	})
	return available
}

// selectFallbackChain takes the top models and guarantees the chain is not
// all-local: a box whose only provider is the local runtime has no fallback when
// that runtime is down, so the last slot is traded for the best cloud model
// available. Pure. Expects ranked input.
func selectFallbackChain(ranked []modelEntry, maxChain int) []modelEntry {
	if maxChain > len(ranked) {
		maxChain = len(ranked)
	}
	if maxChain == 0 {
		return nil
	}
	chain := append([]modelEntry(nil), ranked[:maxChain]...)

	allLocal := true
	for _, m := range chain {
		if !m.local {
			allLocal = false
			break
		}
	}
	if allLocal && len(ranked) > maxChain {
		for _, m := range ranked[maxChain:] {
			if !m.local {
				chain[maxChain-1] = m
				break
			}
		}
	}
	return chain
}

// mergeModelChain appends the recommended models the config does not already
// carry, preserving the operator's current primary and fallback order. Pure.
func mergeModelChain(currentPrimary string, currentFallbacks, recommended []string) (primary string, fallbacks []string) {
	primary = currentPrimary
	if primary == "" && len(recommended) > 0 {
		primary = recommended[0]
	}
	existing := map[string]bool{primary: true}
	for _, f := range currentFallbacks {
		existing[f] = true
	}
	fallbacks = append([]string{}, currentFallbacks...)
	for _, name := range recommended {
		if !existing[name] {
			fallbacks = append(fallbacks, name)
			existing[name] = true
		}
	}
	return primary, fallbacks
}
