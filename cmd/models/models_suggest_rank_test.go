package models

import (
	"math"
	"strings"
	"testing"

	"roboticus/internal/db"
)

// The scoring and chain policy used to be welded to a blocking fmt.Scanln inside
// a 228-line function, so the part that decides what an operator's box will
// actually run could not be tested at all. These encode the policy itself.

func known(avg float64) measuredQualityInfo {
	return measuredQualityInfo{known: true, avgQuality: avg, observations: 5}
}

// WHY: cost must only ever break ties WITHIN a locality tier. The penalty is
// capped below the locality bonus on purpose — if cost could outweigh locality,
// the most expensive cloud model on the box could sink below a local one and,
// worse, a cheap cloud model could displace the local primary the cold-start
// recommender exists to prefer.
func TestScoreAndRankModels_CostNeverOutweighsLocality(t *testing.T) {
	ranked := scoreAndRankModels([]modelEntry{
		{name: "cloud/cheap", local: false, costRate: 0, measured: known(0.95)},
		{name: "local/unknown", local: true, costRate: 0},
	})
	if ranked[0].name != "local/unknown" {
		t.Fatalf("an unmeasured LOCAL model must outrank a top-scoring free cloud model; got %q first", ranked[0].name)
	}
}

// WHY: the penalty is normalized against the most expensive model discovered, so
// it is relative, not absolute. Two cloud models at the same quality must order
// by price, and the cheapest must never be penalized.
func TestScoreAndRankModels_PenalizesCostWithinCloudTier(t *testing.T) {
	ranked := scoreAndRankModels([]modelEntry{
		{name: "cloud/pricey", costRate: 0.0001, measured: known(0.80)},
		{name: "cloud/cheap", costRate: 0.0000001, measured: known(0.80)},
	})
	if ranked[0].name != "cloud/cheap" {
		t.Fatalf("at equal quality the cheaper cloud model must rank first; got %q", ranked[0].name)
	}
	if ranked[0].score >= 0.80 {
		t.Errorf("the cheap model still carries a proportional penalty, got score %.4f", ranked[0].score)
	}
	if want := 0.80 - maxCostPenalty; math.Abs(ranked[1].score-want) > 1e-9 {
		t.Errorf("the most expensive model must carry the FULL penalty; got %.4f want %.4f", ranked[1].score, want)
	}
}

// WHY: an unmeasured model is scored as mediocre-but-usable rather than
// excluded. Excluding it would make a fresh box with only unmeasured models
// recommend nothing at all, which is the cold-start case this command is for.
func TestScoreAndRankModels_UnknownQualityIsUsableNotExcluded(t *testing.T) {
	ranked := scoreAndRankModels([]modelEntry{{name: "cloud/never-measured"}})
	if len(ranked) != 1 {
		t.Fatalf("an unmeasured model must still be ranked, got %d entries", len(ranked))
	}
	if ranked[0].score != unknownQualityScore {
		t.Errorf("unmeasured score = %.2f, want %.2f", ranked[0].score, unknownQualityScore)
	}
}

// WHY: THE RESILIENCE RULE. A chain that is entirely local has no fallback when
// the local runtime is down — the exact outage the fallback chain exists to
// survive. The last slot is traded for the best cloud model even though every
// cloud model scored lower.
func TestSelectFallbackChain_TradesLastSlotForCloudResilience(t *testing.T) {
	ranked := scoreAndRankModels([]modelEntry{
		{name: "local/a", local: true, measured: known(0.9)},
		{name: "local/b", local: true, measured: known(0.8)},
		{name: "local/c", local: true, measured: known(0.7)},
		{name: "cloud/best", measured: known(0.95)},
		{name: "cloud/worse", measured: known(0.5)},
	})
	chain := selectFallbackChain(ranked, 3)
	if len(chain) != 3 {
		t.Fatalf("chain length = %d, want 3", len(chain))
	}
	if chain[2].name != "cloud/best" {
		t.Fatalf("an all-local chain must trade its last slot for the BEST cloud model; got %q", chain[2].name)
	}
	if chain[0].name != "local/a" || chain[1].name != "local/b" {
		t.Errorf("the primary and first fallback must be untouched; got %q, %q", chain[0].name, chain[1].name)
	}
}

// WHY: the swap is a resilience trade, not a rule that a cloud model always
// belongs in the chain. When the scan found only local models there is nothing
// to trade for, and dropping a slot would shorten the chain for no gain.
func TestSelectFallbackChain_KeepsAllLocalWhenNoCloudExists(t *testing.T) {
	ranked := scoreAndRankModels([]modelEntry{
		{name: "local/a", local: true, measured: known(0.9)},
		{name: "local/b", local: true, measured: known(0.8)},
		{name: "local/c", local: true, measured: known(0.7)},
	})
	chain := selectFallbackChain(ranked, 2)
	if len(chain) != 2 || chain[0].name != "local/a" || chain[1].name != "local/b" {
		t.Fatalf("with no cloud model available the top local models stand; got %+v", chain)
	}
}

func TestSelectFallbackChain_ClampsToWhatWasFound(t *testing.T) {
	chain := selectFallbackChain([]modelEntry{{name: "only"}}, recommendedChainLength)
	if len(chain) != 1 {
		t.Fatalf("chain length = %d, want 1", len(chain))
	}
	if chain := selectFallbackChain(nil, recommendedChainLength); len(chain) != 0 {
		t.Fatalf("an empty scan yields no chain, got %+v", chain)
	}
}

// WHY: merge is the "keep what I chose" option. The operator's primary and their
// existing fallback ORDER must survive, and a model already in the chain must not
// be appended a second time — a duplicated fallback wastes a retry slot on a
// provider that just failed.
func TestMergeModelChain_PreservesOperatorChoiceAndDeduplicates(t *testing.T) {
	primary, fallbacks := mergeModelChain(
		"mine/primary",
		[]string{"mine/fb1", "shared/model"},
		[]string{"rec/top", "shared/model", "mine/primary", "rec/other"},
	)
	if primary != "mine/primary" {
		t.Fatalf("merge must keep the operator's primary; got %q", primary)
	}
	want := []string{"mine/fb1", "shared/model", "rec/top", "rec/other"}
	if len(fallbacks) != len(want) {
		t.Fatalf("fallbacks = %v, want %v", fallbacks, want)
	}
	for i := range want {
		if fallbacks[i] != want[i] {
			t.Fatalf("fallbacks = %v, want %v (existing order first, then new, no duplicates)", fallbacks, want)
		}
	}
}

// WHY: with no primary configured yet, merge must still produce a usable chain
// rather than an empty primary that would fail every route.
func TestMergeModelChain_AdoptsRecommendedPrimaryWhenUnset(t *testing.T) {
	primary, fallbacks := mergeModelChain("", nil, []string{"rec/top", "rec/second"})
	if primary != "rec/top" {
		t.Fatalf("primary = %q, want the top recommendation", primary)
	}
	if len(fallbacks) != 1 || fallbacks[0] != "rec/second" {
		t.Fatalf("fallbacks = %v, want the remaining recommendation only (the primary must not repeat)", fallbacks)
	}
}

func TestAggregateMeasuredQuality_WeightedByObservationCount(t *testing.T) {
	agg := aggregateMeasuredQuality([]db.ExerciseScorecardEntry{
		{Model: "local/qwen", IntentClass: "TOOL_USE", AvgQuality: 0.90, Count: 3},
		{Model: "local/qwen", IntentClass: "CODING", AvgQuality: 0.50, Count: 1},
		{Model: "local/zero", IntentClass: "CODING", AvgQuality: 1.00, Count: 0},
	})
	if _, exists := agg["local/zero"]; exists {
		t.Fatal("zero-count scorecard rows must not count as measured evidence")
	}
	got, ok := agg["local/qwen"]
	if !ok || !got.known {
		t.Fatalf("expected measured summary for local/qwen, got %+v", got)
	}
	if got.observations != 4 {
		t.Fatalf("observations = %d, want 4", got.observations)
	}
	if math.Abs(got.avgQuality-0.80) > 1e-9 {
		t.Fatalf("weighted avgQuality = %.4f, want 0.80", got.avgQuality)
	}
	if got.bestIntent != "TOOL_USE" || got.worstIntent != "CODING" {
		t.Fatalf("best/worst = %q/%q, want TOOL_USE/CODING", got.bestIntent, got.worstIntent)
	}
}

func TestUnmeasuredExerciseAdvice_RecommendsLocalModelFirst(t *testing.T) {
	ranked := scoreAndRankModels([]modelEntry{
		{name: "cloud/deepseek", local: false},
		{name: "ollama/qwen3", local: true},
	})
	if hasMeasuredModels(ranked) {
		t.Fatal("expected unmeasured scan to report hasMeasuredModels=false")
	}
	advice := unmeasuredExerciseAdvice(ranked)
	if !strings.Contains(advice, "roboticus models exercise ollama/qwen3") {
		t.Fatalf("advice = %q, want recommendation to exercise local model first", advice)
	}
}
