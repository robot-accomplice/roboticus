package models

// Code organization: test file split by responsibility (~500-line cap).

import (
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestFilterActiveComparisonRows_KeepsOnlyRoutedEnabledProviders(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.Primary = "openrouter/openai/gpt-4o-mini"
	cfg.Models.Fallback = []string{"ollama/gemma4"}
	cfg.Providers = map[string]core.ProviderConfig{
		"openrouter": {URL: "https://openrouter.example"},
	}

	rows := []comparisonRow{
		{Model: "openrouter/openai/gpt-4o-mini"},
		{Model: "ollama/gemma4"},
		{Model: "anthropic/claude-opus-4.1"},
	}
	filtered := filterActiveComparisonRows(rows, cfg)
	if len(filtered) != 1 {
		t.Fatalf("filtered rows = %d, want 1", len(filtered))
	}
	if filtered[0].Model != "openrouter/openai/gpt-4o-mini" {
		t.Fatalf("filtered model = %q, want openrouter primary", filtered[0].Model)
	}
}

func TestComparisonRowActive_MatchesRoutingAliasesAndProviderPresence(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.Primary = "openrouter/openai/gpt-4o-mini"
	cfg.Models.Fallback = []string{"ollama/gemma4"}
	cfg.Providers = map[string]core.ProviderConfig{
		"openrouter": {URL: "https://openrouter.example"},
		"ollama":     {URL: "http://127.0.0.1:11434"},
	}

	if !comparisonRowActive(cfg, "ollama/gemma4:latest") {
		t.Fatal("expected :latest alias to match configured fallback with enabled provider")
	}
	if comparisonRowActive(cfg, "anthropic/claude-opus-4.1") {
		t.Fatal("model not in routing should be inactive")
	}
	if comparisonRowActive(cfg, "ollama/retired-model") {
		t.Fatal("model in routing chain name only should not match unrelated ollama model")
	}
}

func TestBuildComparisonRows_MergesAliasModelNames(t *testing.T) {
	rows := buildComparisonRows(llm.ExerciseReport{}, []db.ExerciseScorecardEntry{
		{Model: "ollama/phi4-mini:latest", IntentClass: "TOOL_USE", AvgQuality: 0.83, AvgLatencyMs: 1200, Count: 5},
		{Model: "ollama/phi4-mini", IntentClass: "CODING", AvgQuality: 0.70, AvgLatencyMs: 900, Count: 3},
	})
	if len(rows) != 1 {
		t.Fatalf("comparison rows = %d, want 1 merged alias row", len(rows))
	}
	if rows[0].Intent["TOOL_USE"] != 0.83 || rows[0].Intent["CODING"] != 0.70 {
		t.Fatalf("merged intent evidence = %#v", rows[0].Intent)
	}
}

func TestMarkRoutingModels_FlagsConfiguredAliases(t *testing.T) {
	cfg := testModelsConfig("openrouter/openai/gpt-4o-mini", []string{"ollama/phi4-mini"})
	rows := markRoutingModels([]comparisonRow{{Model: "ollama/phi4-mini:latest"}}, cfg)
	if len(rows) != 1 || !rows[0].InRouting {
		t.Fatalf("routing flag = %#v, want InRouting true for alias", rows)
	}
}

func TestFilterActiveComparisonRows_DropsScorecardOnlyModels(t *testing.T) {
	cfg := testModelsConfig("openrouter/openai/gpt-4o-mini", []string{"ollama/gemma4"})
	cfg.Providers = map[string]core.ProviderConfig{
		"openrouter": {URL: "https://openrouter.example"},
		"ollama":     {URL: "http://127.0.0.1:11434"},
	}
	rows := filterActiveComparisonRows([]comparisonRow{
		{Model: "ollama/phi4-mini:latest"},
		{Model: "ollama/gemma4"},
	}, cfg)
	if len(rows) != 1 || rows[0].Model != "ollama/gemma4" {
		t.Fatalf("active rows = %#v, want only configured routing model", rows)
	}
}

func TestPrintModelComparisonRowsRendersQualitativeGrades(t *testing.T) {
	rows := []comparisonRow{{
		Model:           "openrouter/openai/gpt-4o-mini",
		AvgQuality:      0.84,
		Intent:          map[string]float64{"TOOL_USE": 0.84},
		ObservedIntents: 1,
		AvgLatencyMs:    1200,
	}}
	out := captureStdout(t, func() {
		printModelComparisonRows("Model Comparison", rows, false, false)
	})
	for _, want := range []string{"GRADE", "B-", "1/7", "1.200s", "MODEL AVG TIME"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Model Comparison:") {
		t.Fatalf("comparison heading should use the shared section style, not a bespoke colon heading:\n%s", out)
	}
	if !strings.Contains(out, "▌ Model Comparison\n\n") {
		t.Fatalf("comparison heading missing shared section style and blank line:\n%s", out)
	}
	headerIdx := strings.Index(out, "EVID")
	evidenceIdx := strings.Index(out, "1/7")
	if headerIdx < 0 || evidenceIdx < 0 || evidenceIdx < headerIdx {
		t.Fatalf("evidence column was not rendered under its header:\n%s", out)
	}
}

func TestPreviousBenchmarkEvidenceComputesWeightedAggregateAndIntentGrades(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	previous := buildPreviousBenchmarkEvidence([]db.ExerciseScorecardEntry{
		{Model: "model-a", IntentClass: "TOOL_USE", AvgQuality: 0.90, Count: 3},
		{Model: "model-a", IntentClass: "CODING", AvgQuality: 0.60, Count: 1},
	})
	got := previous["model-a"]
	if got.Count != 4 {
		t.Fatalf("previous count = %d, want 4", got.Count)
	}
	if got.AvgQuality < 0.82 || got.AvgQuality > 0.83 {
		t.Fatalf("weighted avg = %.3f, want about 0.825", got.AvgQuality)
	}
	if got.Intent["TOOL_USE"] != 0.90 || got.Intent["CODING"] != 0.60 {
		t.Fatalf("intent map = %#v", got.Intent)
	}
	if delta := formatQualitativeGradeChange(0.90, 0.84); delta != "A- -> B-" {
		t.Fatalf("grade delta = %q, want A- -> B-", delta)
	}
}

func TestPrintModelComparisonRows_ExplainsIntentClasses(t *testing.T) {
	cases := map[string]string{
		"EXECUTION":     "direct task completion",
		"DELEGATION":    "orchestration and handoff",
		"INTROSPECTION": "self-assessment and limits",
		"CONVERSATION":  "natural dialogue",
		"MEMORY_RECALL": "continuity and memory use",
		"TOOL_USE":      "tool selection and results",
		"CODING":        "code reasoning and artifacts",
	}
	for intent, want := range cases {
		got := formatIntentClassLabel(intent)
		if !strings.Contains(got, want) {
			t.Fatalf("formatIntentClassLabel(%q) = %q, want description %q", intent, got, want)
		}
	}
}

func TestBuildComparisonRows_MergesHistoricalScorecardEntriesWithFreshResults(t *testing.T) {
	report := llm.ExerciseReport{
		Models: []llm.ModelExerciseResult{
			{
				Model: "moonshot/kimi-k2.6",
				IntentQuality: map[string]float64{
					"CONVERSATION": 0.84,
				},
				Latencies: map[string][]int64{
					"CONVERSATION": {2800, 8500},
				},
			},
		},
	}

	rows := buildComparisonRows(report, []db.ExerciseScorecardEntry{
		{Model: "moonshot/kimi-k2.6", IntentClass: "CONVERSATION", AvgQuality: 0.72, AvgLatencyMs: 20000, Count: 5},
		{Model: "moonshot/kimi-k2.6", IntentClass: "CODING", AvgQuality: 0.65, AvgLatencyMs: 30000, Count: 5},
		{Model: "anthropic/claude-opus-4.1", IntentClass: "CONVERSATION", AvgQuality: 0.91, AvgLatencyMs: 12000, Count: 5},
		{Model: "anthropic/claude-opus-4.1", IntentClass: "CODING", AvgQuality: 0.89, AvgLatencyMs: 8000, Count: 5},
	})
	if len(rows) != 2 {
		t.Fatalf("comparison rows = %d, want 2", len(rows))
	}

	var sawFresh bool
	var sawHistorical bool
	for _, row := range rows {
		switch row.Model {
		case "moonshot/kimi-k2.6":
			sawFresh = true
			if !row.Exercised {
				t.Fatalf("fresh row should be marked exercised")
			}
			if !row.FreshEfficacyEvidence {
				t.Fatalf("fresh row should be marked as fresh efficacy evidence")
			}
			if row.Intent["CONVERSATION"] != 0.84 {
				t.Fatalf("fresh conversation quality = %.2f, want 0.84", row.Intent["CONVERSATION"])
			}
			if row.Intent["CODING"] != 0.65 {
				t.Fatalf("historical coding quality was not preserved: %.2f, want 0.65", row.Intent["CODING"])
			}
			if row.AvgQuality != 0.21285714285714286 {
				t.Fatalf("merged avg quality = %.4f, want seven-intent aggregate 0.2129", row.AvgQuality)
			}
			if row.AvgLatencyMs != 23042 {
				t.Fatalf("merged avg latency = %d, want 23042", row.AvgLatencyMs)
			}
			if row.ObservedIntents != 2 {
				t.Fatalf("merged evidence coverage = %d, want 2", row.ObservedIntents)
			}
		case "anthropic/claude-opus-4.1":
			sawHistorical = true
			if row.Exercised {
				t.Fatalf("historical row must not be marked exercised")
			}
			if row.Intent["CONVERSATION"] != 0.91 {
				t.Fatalf("historical conversation quality = %.2f, want 0.91", row.Intent["CONVERSATION"])
			}
			if row.Intent["CODING"] != 0.89 {
				t.Fatalf("historical coding quality = %.2f, want 0.89", row.Intent["CODING"])
			}
			if row.AvgLatencyMs != 10000 {
				t.Fatalf("historical avg latency = %d, want 10000", row.AvgLatencyMs)
			}
			if row.ObservedIntents != 2 {
				t.Fatalf("historical evidence coverage = %d, want 2", row.ObservedIntents)
			}
		}
	}
	if !sawFresh || !sawHistorical {
		t.Fatalf("expected both fresh and historical models, sawFresh=%v sawHistorical=%v", sawFresh, sawHistorical)
	}
}

func TestBuildComparisonRows_AggregateQualityCountsMissingCanonicalIntentSlicesAsZero(t *testing.T) {
	rows := buildComparisonRows(llm.ExerciseReport{}, []db.ExerciseScorecardEntry{
		{Model: "ollama/qwen2.5-coder:14b", IntentClass: "TOOL_USE", AvgQuality: 0.86, AvgLatencyMs: 52000, Count: 5},
	})
	if len(rows) != 1 {
		t.Fatalf("comparison rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.ObservedIntents != 1 {
		t.Fatalf("observed intents = %d, want 1", row.ObservedIntents)
	}
	want := 0.86 / float64(len(canonicalExerciseIntents))
	if row.AvgQuality != want {
		t.Fatalf("avg quality = %.4f, want %.4f", row.AvgQuality, want)
	}
}

func TestBuildComparisonRows_DoesNotOverwriteHistoricalEvidenceWithValidityOnlyFreshRun(t *testing.T) {
	report := llm.ExerciseReport{
		Models: []llm.ModelExerciseResult{
			{
				Model:         "ollama/phi4-mini:latest",
				IntentQuality: map[string]float64{},
				Latencies: map[string][]int64{
					"TOOL_USE": {12, 13, 14, 15, 16},
				},
			},
		},
	}

	rows := buildComparisonRows(report, []db.ExerciseScorecardEntry{
		{Model: "ollama/phi4-mini:latest", IntentClass: "TOOL_USE", AvgQuality: 0.83, AvgLatencyMs: 1200, Count: 5},
	})
	if len(rows) != 1 {
		t.Fatalf("comparison rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if !row.Exercised {
		t.Fatal("fresh validity-only run should still be marked exercised")
	}
	if row.FreshEfficacyEvidence {
		t.Fatal("validity-only run must not be marked as fresh efficacy evidence")
	}
	if row.Intent["TOOL_USE"] != 0.83 {
		t.Fatalf("tool-use quality = %.2f, want historical evidence preserved", row.Intent["TOOL_USE"])
	}
	if row.ObservedIntents != 1 {
		t.Fatalf("observed intents = %d, want historical 1", row.ObservedIntents)
	}
	if row.AvgLatencyMs != 1200 {
		t.Fatalf("avg latency = %d, want historical latency preserved", row.AvgLatencyMs)
	}
}

func TestBuildComparisonRows_FreshValidityOnlyRunDoesNotCreateEvidenceCoverage(t *testing.T) {
	report := llm.ExerciseReport{
		Models: []llm.ModelExerciseResult{
			{
				Model:         "ollama/qwen32b-tq",
				IntentQuality: map[string]float64{},
				Latencies: map[string][]int64{
					"TOOL_USE": {6100},
				},
			},
		},
	}

	rows := buildComparisonRows(report, nil)
	if len(rows) != 1 {
		t.Fatalf("comparison rows = %d, want exercised validity-only row", len(rows))
	}
	row := rows[0]
	if !row.Exercised {
		t.Fatal("fresh validity-only row should still be marked exercised")
	}
	if row.FreshEfficacyEvidence {
		t.Fatal("validity-only row must not be marked as fresh efficacy evidence")
	}
	if row.ObservedIntents != 0 {
		t.Fatalf("observed intents = %d, want 0 for validity-only run", row.ObservedIntents)
	}
	if row.AvgQuality != 0 {
		t.Fatalf("avg quality = %.2f, want 0 with no efficacy evidence", row.AvgQuality)
	}
	if len(row.Intent) != 0 {
		t.Fatalf("intent evidence = %#v, want none", row.Intent)
	}
}

func TestRenderExerciseReport_DistinguishesUnattemptedAndExcludedIntentSlices(t *testing.T) {
	report := llm.ExerciseReport{
		Models: []llm.ModelExerciseResult{
			{
				Model:                "deepseek/deepseek-v4-flash",
				Pass:                 1,
				Fail:                 1,
				AvgQuality:           0.86,
				IntentQuality:        map[string]float64{"TOOL_USE": 0.86},
				IntentAttempts:       map[string]int{"TOOL_USE": 1, "MEMORY_RECALL": 1},
				IntentEfficacyCounts: map[string]int{"TOOL_USE": 1},
				Latencies:            map[string][]int64{"TOOL_USE": {1800}},
				PhaseLatencies:       map[string][]int64{"model": {1800}},
			},
		},
	}

	out := captureStdout(t, func() {
		renderExerciseReport(report, nil, nil, 0)
	})

	if !strings.Contains(out, "EXECUTION") || !strings.Contains(out, "not exercised") {
		t.Fatalf("unattempted intent was not labelled as not exercised:\n%s", out)
	}
	if !strings.Contains(out, "MEMORY_RECALL") || !strings.Contains(out, "excluded from efficacy") {
		t.Fatalf("validity-only intent was not labelled as excluded from efficacy:\n%s", out)
	}
	if !strings.Contains(out, "TOOL_USE") || !strings.Contains(out, "0.86") {
		t.Fatalf("evaluable intent quality was not rendered:\n%s", out)
	}
}

// TestTruncateBenchmarkModel_KeepsRowsDistinguishable encodes what the comparison
// table is FOR (Rule 9): telling models apart. A model identifier carries its
// identity in the SUFFIX -- size, variant, quantisation -- while the head is a
// provider prefix shared across every row from that provider. Tail-truncating it
// therefore collapses precisely the rows an operator opened the table to compare;
// measured as "bundled-llama.cpp/Qwen2.5-C..." against "Qwen2.5-3...", which name
// different models and read the same.
//
// The assertions are on the PROPERTY (distinct in, distinct out; suffix survives;
// fits the column), not on an exact rendering, so the test still fails if the
// elision strategy changes but stops distinguishing.
func TestTruncateBenchmarkModel_KeepsRowsDistinguishable(t *testing.T) {
	const small = "bundled-llama.cpp/Qwen2.5-Coder-7B-Instruct"
	const large = "bundled-llama.cpp/Qwen2.5-Coder-32B-Instruct"

	gotSmall := truncateBenchmarkModel(small, benchmarkModelColumnWidth)
	gotLarge := truncateBenchmarkModel(large, benchmarkModelColumnWidth)

	if gotSmall == gotLarge {
		t.Fatalf("a 7B and a 32B both render as %q; the table cannot tell them apart", gotSmall)
	}
	if !strings.HasSuffix(gotSmall, "7B-Instruct") {
		t.Errorf("gotSmall = %q, want the distinguishing suffix 7B-Instruct preserved", gotSmall)
	}
	if !strings.HasSuffix(gotLarge, "32B-Instruct") {
		t.Errorf("gotLarge = %q, want the distinguishing suffix 32B-Instruct preserved", gotLarge)
	}
	for _, got := range []string{gotSmall, gotLarge} {
		if n := len([]rune(got)); n > benchmarkModelColumnWidth {
			t.Errorf("%q is %d runes, over the %d-rune MODEL column", got, n, benchmarkModelColumnWidth)
		}
	}
	if got := truncateBenchmarkModel("mlx/Qwen3-30B", benchmarkModelColumnWidth); got != "mlx/Qwen3-30B" {
		t.Errorf("a name that already fits must pass through unchanged, got %q", got)
	}
}
