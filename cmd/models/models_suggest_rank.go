// Code organization: part of package models, split from models_suggest.go
// (~500-line file cap, ~120-line function cap).

package models

import (
	"sort"

	"roboticus/internal/llm"
)

// Composite-score weights for the cold-start recommender. Named because they are
// the policy: an unmeasured model is treated as mediocre-but-usable, locality is
// worth more than the gap between two unmeasured models, and cost only ever
// breaks ties within a locality tier (the penalty is smaller than the bonus, so
// no amount of cost can push a local model below a cloud one).
const (
	unknownQualityScore = 0.30
	localityBonus       = 0.15
	maxCostPenalty      = 0.20
	// recommendedChainLength is the primary plus five fallbacks: long enough to
	// survive a provider outage, short enough to read at a glance.
	recommendedChainLength = 6
)

// modelEntry is one discovered model and the inputs to its ranking.
type modelEntry struct {
	name     string
	local    bool
	costRate float64
	quality  llm.BaselineQualityInfo
	score    float64 // composite ranking score
}

// scoreAndRankModels computes each model's composite score and orders the slice
// in place: quality baseline, plus a locality bonus, minus a cost penalty
// normalized against the most expensive model discovered. Pure — no config, no
// terminal, no I/O — so the policy this encodes is testable on its own.
func scoreAndRankModels(available []modelEntry) []modelEntry {
	maxCost := 0.0
	for _, m := range available {
		if m.costRate > maxCost {
			maxCost = m.costRate
		}
	}
	for i := range available {
		m := &available[i]
		if m.quality.Known {
			m.score = m.quality.AvgQuality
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
