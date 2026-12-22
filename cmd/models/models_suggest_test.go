package models

import (
	"os"
	"strings"
	"testing"
)

// suggestLess encodes the cold-start recommender's local-first policy. WHY it
// matters: before this, a cloud model's uncalibrated baseline PRIOR (0.76-0.91)
// outranked a fitting local model (0.30 + 0.15 locality), so `suggest` defaulted a
// capable local box to a PAID cloud chain on a fresh install.
func TestSuggestLess_LocalFirstOverCloudPrior(t *testing.T) {
	// THE BUG FIX: a local model with a LOWER prior must still rank ahead of a cloud
	// model with a HIGHER prior — locality is a tier, not a tie-breaker.
	if !suggestLess(true, false, 0.45, 0.90, "bundled-llama.cpp/bundled-local", "openrouter/deepseek") {
		t.Fatal("local must rank before cloud even with a lower prior score")
	}
	// Cloud must never rank before local.
	if suggestLess(false, true, 0.90, 0.10, "cloud", "local") {
		t.Fatal("cloud must not rank before local")
	}
	// Within the cloud tier, higher score wins.
	if !suggestLess(false, false, 0.80, 0.50, "a", "b") {
		t.Fatal("among cloud, higher score wins")
	}
	// Within the local tier, higher score wins.
	if !suggestLess(true, true, 0.60, 0.40, "x", "y") {
		t.Fatal("among local, higher score wins")
	}
}

func TestSuggestRationale_MeasuredOnlyNoColdStartPriors(t *testing.T) {
	unmeasured := suggestRationale(modelEntry{
		name:  "openrouter/deepseek-v4",
		local: false,
	})
	if !strings.Contains(unmeasured, "unmeasured") || !strings.Contains(unmeasured, "kopos models exercise openrouter/deepseek-v4") {
		t.Fatalf("unmeasured rationale = %q, want unmeasured + exercise guidance", unmeasured)
	}
	if strings.Contains(strings.ToLower(unmeasured), "prior") {
		t.Fatalf("unmeasured rationale must not cite cold-start priors: %q", unmeasured)
	}

	measured := suggestRationale(modelEntry{
		name:  "ollama/qwen3",
		local: true,
		measured: measuredQualityInfo{
			known:        true,
			avgQuality:   0.85,
			observations: 6,
			bestIntent:   "TOOL_USE",
			bestQuality:  0.95,
			worstIntent:  "CODING",
			worstQuality: 0.70,
		},
	})
	if !strings.Contains(measured, "measured quality 85% (6 obs)") {
		t.Fatalf("measured rationale = %q, want measured quality percentage and obs count", measured)
	}
	if !strings.Contains(measured, "strongest tool_use (95%)") {
		t.Fatalf("measured rationale = %q, want strongest intent summary", measured)
	}
}

func TestModelsSuggest_DoesNotUseColdStartPriors(t *testing.T) {
	raw, err := os.ReadFile("models_suggest.go")
	if err != nil {
		t.Fatalf("read models_suggest.go: %v", err)
	}
	src := string(raw)
	for _, banned := range []string{"LookupBaselineQuality", "BaselinePriorLabel"} {
		if strings.Contains(src, banned) {
			t.Fatalf("models_suggest.go must not use cold-start priors (%q)", banned)
		}
	}
}
