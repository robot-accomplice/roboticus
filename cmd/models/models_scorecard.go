// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"encoding/json"
	"fmt"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"os"
	"slices"
	"strings"
)

// printLatencyScorecard prints per-intent model-attributable latency
// (Avg/P50/P95). Whole-turn timing remains in Phase Timing/RCA output.
// Matches the Rust reference's exercise_single_model_iterations() output.
func printLatencyScorecard(latencies map[string][]int64) {
	if len(latencies) == 0 {
		return
	}

	fmt.Println()
	_ = printBenchmarkSectionTitle(os.Stdout, "Model latency by intent")

	var allLatencies []int64
	rows := [][]string{}
	// Render every intent class the matrix exercises, sourced from
	// llm.AllIntentClasses so a future new class (CODING landed in
	// v1.0.6; more may follow) automatically appears in the latency
	// scorecard without further edits here.
	intentsOrdered := llm.AllIntentClasses()
	intents := make([]string, 0, len(intentsOrdered))
	for _, ic := range intentsOrdered {
		intents = append(intents, ic.String())
	}
	for _, intent := range intents {
		times, ok := latencies[intent]
		if !ok || len(times) == 0 {
			continue
		}
		allLatencies = append(allLatencies, times...)
		sorted := make([]int64, len(times))
		copy(sorted, times)
		sortInt64s(sorted)

		avg := float64(sumInt64s(sorted)) / float64(len(sorted)) / 1000.0
		p50 := float64(sorted[len(sorted)/2]) / 1000.0
		p95idx := int(float64(len(sorted)) * 0.95)
		if p95idx >= len(sorted) {
			p95idx = len(sorted) - 1
		}
		p95 := float64(sorted[p95idx]) / 1000.0

		rows = append(rows, []string{intent, formatSeconds(avg), formatSeconds(p50), formatSeconds(p95)})
	}

	// All-intents aggregate row.
	if len(allLatencies) > 0 {
		sorted := make([]int64, len(allLatencies))
		copy(sorted, allLatencies)
		sortInt64s(sorted)

		avg := float64(sumInt64s(sorted)) / float64(len(sorted)) / 1000.0
		p50 := float64(sorted[len(sorted)/2]) / 1000.0
		p95idx := int(float64(len(sorted)) * 0.95)
		if p95idx >= len(sorted) {
			p95idx = len(sorted) - 1
		}
		p95 := float64(sorted[p95idx]) / 1000.0

		rows = append(rows, []string{"ALL", formatSeconds(avg), formatSeconds(p50), formatSeconds(p95)})
	}
	printBenchmarkTimingTable(rows)
}

func printPhaseLatencyScorecard(latencies map[string][]int64) {
	if len(latencies) == 0 {
		return
	}
	order := []string{"MODEL_INFERENCE", "TOOL_EXECUTION", "FRAMEWORK_OVERHEAD", "TOTAL_PIPELINE"}
	labels := map[string]string{
		"MODEL_INFERENCE":    "Model Inference",
		"TOOL_EXECUTION":     "Tool Execution",
		"FRAMEWORK_OVERHEAD": "Framework Overhead",
		"TOTAL_PIPELINE":     "Total Pipeline",
	}

	anyRows := false
	for _, key := range order {
		if len(latencies[key]) > 0 {
			anyRows = true
			break
		}
	}
	if !anyRows {
		return
	}

	fmt.Println()
	_ = printBenchmarkSectionTitle(os.Stdout, "Phase timing")
	rows := [][]string{}
	for _, key := range order {
		times := latencies[key]
		if len(times) == 0 {
			continue
		}
		sorted := make([]int64, len(times))
		copy(sorted, times)
		sortInt64s(sorted)

		avg := float64(sumInt64s(sorted)) / float64(len(sorted)) / 1000.0
		p50 := float64(sorted[len(sorted)/2]) / 1000.0
		p95idx := int(float64(len(sorted)) * 0.95)
		if p95idx >= len(sorted) {
			p95idx = len(sorted) - 1
		}
		p95 := float64(sorted[p95idx]) / 1000.0
		rows = append(rows, []string{labels[key], formatSeconds(avg), formatSeconds(p50), formatSeconds(p95)})
	}
	printBenchmarkTimingTable(rows)
}

func printBenchmarkTimingTable(rows [][]string) {
	if len(rows) == 0 {
		return
	}
	fmt.Println(benchmarkCLITheme().CLITable("    ", []core.CLITableColumn{
		{Header: "Metric"},
		{Header: "Avg", Align: core.CLIAlignRight},
		{Header: "P50", Align: core.CLIAlignRight},
		{Header: "P95", Align: core.CLIAlignRight},
	}, rows))
}

func formatSeconds(value float64) string {
	return fmt.Sprintf("%.1fs", value)
}

func sortInt64s(s []int64) {
	slices.Sort(s)
}

func sumInt64s(s []int64) int64 {
	var total int64
	for _, v := range s {
		total += v
	}
	return total
}

func decodeExerciseConfig(config map[string]any) *core.Config {
	if len(config) == 0 {
		return nil
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return nil
	}
	var cfg core.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil
	}
	return &cfg
}

// isCloudModel reports whether the given model's provider is cloud-hosted.
// Cloud models skip warm-up in the baseline harness because "cold start"
// for them is opaque (provider-side model routing, autoscaler spin-up,
// etc.) and measuring it from the client produces noise, not signal.
// The inverse of the local-provider check in resolveModelTimeout.
func isCloudModel(config map[string]any, model string) bool {
	return !llm.ExerciseModelIsLocal(decodeExerciseConfig(config), model)
}

// Warm-up orchestration (runWarmupStage, runWarmupCall) moved to
// internal/llm.RunWarmupStage + internal/llm.WarmupSender in the v1.0.6
// consolidation. CLI exercise now builds a local benchmark runtime and uses
// modelbench.PipelineWarmupSender directly; it must not loop through the HTTP
// API because benchmarking is an in-process measurement surface.

// qualityBar renders a visual quality bar: ████████░░ for 0.8.
func qualityBar(q float64) string {
	if q < 0 {
		q = 0
	}
	if q > 1 {
		q = 1
	}
	filled := int(q * float64(benchmarkQualityBarWidth))
	if filled > benchmarkQualityBarWidth {
		filled = benchmarkQualityBarWidth
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", benchmarkQualityBarWidth-filled)
}

func truncateBenchmarkField(value string, width int) string {
	value = strings.TrimSpace(value)
	if width <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= width {
		return value
	}
	if width <= len(benchmarkEllipsis) {
		return string(runes[:width])
	}
	return string(runes[:width-len(benchmarkEllipsis)]) + benchmarkEllipsis
}

// truncateBenchmarkModel shortens a MODEL IDENTIFIER, eliding in the middle so both
// ends survive.
//
// truncateBenchmarkField above cuts the tail, which is right for a prompt selector or
// an outcome, where the head carries the meaning. It is wrong for a model id: the head
// is a provider prefix shared by every row from that provider, and the identity --
// size, variant, quantisation -- is in the suffix. Cutting the tail rendered
// "bundled-llama.cpp/Qwen2.5-Coder-7B" and "bundled-llama.cpp/Qwen2.5-Coder-32B"
// identically, so the comparison table stopped distinguishing the models it exists to
// compare. Keeping both ends preserves the provider AND the variant.
func truncateBenchmarkModel(value string, width int) string {
	value = strings.TrimSpace(value)
	if width <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= width {
		return value
	}
	if width <= len(benchmarkEllipsis) {
		return string(runes[:width])
	}
	// The tail takes the odd rune: it is the more distinguishing end.
	keep := width - len(benchmarkEllipsis)
	tail := (keep + 1) / 2
	head := keep - tail
	return string(runes[:head]) + benchmarkEllipsis + string(runes[len(runes)-tail:])
}
