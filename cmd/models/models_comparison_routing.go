// Code organization: routing-membership filtering + the comparison-table column
// renderer, split from models_comparison.go by responsibility (~500-line cap).

package models

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// filterActiveComparisonRows keeps rows for models in the configured routing
// chain (primary + fallbacks) whose provider is present in effective config.
// Historical scorecard entries for removed models or disabled providers are
// dropped unless the caller opts into --include-inactive.
func filterActiveComparisonRows(rows []comparisonRow, cfg core.Config) []comparisonRow {
	if len(rows) == 0 {
		return rows
	}
	out := make([]comparisonRow, 0, len(rows))
	for _, row := range rows {
		if comparisonRowActive(cfg, row.Model) {
			out = append(out, row)
		}
	}
	return out
}

func comparisonRowActive(cfg core.Config, model string) bool {
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}
	if !modelInConfiguredRouting(cfg, model) {
		return false
	}
	provider, rest := splitComparisonModelSpec(model)
	if rest == "" {
		// Bare model specs in routing resolve at runtime; routing membership is enough.
		return true
	}
	_, ok := cfg.Providers[provider]
	return ok
}

func modelInConfiguredRouting(cfg core.Config, model string) bool {
	for _, configured := range configuredRoutingModels(cfg) {
		if llm.ModelSpecsMatch(model, configured) {
			return true
		}
	}
	return false
}

func splitComparisonModelSpec(spec string) (provider, model string) {
	if i := strings.Index(spec, "/"); i >= 0 {
		return spec[:i], spec[i+1:]
	}
	return spec, ""
}

func markRoutingModels(rows []comparisonRow, cfg core.Config) []comparisonRow {
	configured := configuredRoutingModels(cfg)
	for i := range rows {
		for _, name := range configured {
			if llm.ModelSpecsMatch(rows[i].Model, name) {
				rows[i].InRouting = true
				break
			}
		}
	}
	return rows
}

func configuredRoutingModels(cfg core.Config) []string {
	var names []string
	if primary := strings.TrimSpace(cfg.Models.Primary); primary != "" {
		names = append(names, primary)
	}
	for _, fallback := range cfg.Models.Fallback {
		if fallback = strings.TrimSpace(fallback); fallback != "" {
			names = append(names, fallback)
		}
	}
	return names
}

func preferComparisonDisplayName(current, candidate string) string {
	current = strings.TrimSpace(current)
	candidate = strings.TrimSpace(candidate)
	if current == "" {
		return candidate
	}
	if candidate == "" {
		return current
	}
	if strings.Contains(current, ":") && !strings.Contains(candidate, ":") {
		return candidate
	}
	if !strings.Contains(current, "/") && strings.Contains(candidate, "/") {
		return candidate
	}
	return current
}

// comparisonIntentColumns lists the scored intents in table display order paired
// with their abbreviated header. The header row and every data row iterate this
// single list, so adding or reordering an intent column is a one-line change
// instead of edits across parallel printf format strings.
var comparisonIntentColumns = []struct{ intent, header string }{
	{"EXECUTION", "EXEC"},
	{"DELEGATION", "DELEG"},
	{"INTROSPECTION", "INTRO"},
	{"CONVERSATION", "CONV"},
	{"MEMORY_RECALL", "MEMRC"},
	{"TOOL_USE", "TOOLS"},
	{"CODING", "CODE"},
}

// printComparisonHeader renders the comparison table header. The ROUTE column is
// inserted only when showRouting is set; all other columns are shared.
func printComparisonHeader(showRouting bool) {
	var format strings.Builder
	args := []any{}
	format.WriteString("  %-*s  ")
	args = append(args, benchmarkComparisonRankWidth, "RANK")
	if showRouting {
		format.WriteString("%-*s  ")
		args = append(args, benchmarkComparisonRouteWidth, "ROUTE")
	}
	format.WriteString("%-*s  %-17s  %-*s  %*s")
	args = append(args, benchmarkModelColumnWidth, "MODEL", "QUALITY",
		benchmarkComparisonGradeWidth, "GRADE", benchmarkComparisonEvidWidth, "EVID")
	for _, col := range comparisonIntentColumns {
		format.WriteString("  %*s")
		args = append(args, benchmarkComparisonIntentWidth, col.header)
	}
	format.WriteString("  %*s\n")
	args = append(args, benchmarkComparisonAvgTimeWidth, "MODEL AVG TIME")
	fmt.Printf(format.String(), args...)
}

// printComparisonRow renders one ranked data row, mirroring the column layout in
// printComparisonHeader. The ROUTE cell is emitted only when showRouting is set.
// An unmeasured model is rendered unrated + "--" via comparisonQualityCells.
func printComparisonRow(i int, row comparisonRow, showExercised, showRouting bool) {
	prefix := "  "
	if showExercised && row.Exercised {
		prefix = core.GlyphExclamation + " "
		if row.FreshEfficacyEvidence {
			prefix = core.GlyphStar + " "
		}
	}
	grade, qualityCell := comparisonQualityCells(row.ObservedIntents, row.AvgQuality)
	rankCell := fmt.Sprintf("#%d", i+1)
	if row.ObservedIntents <= 0 {
		rankCell = "--"
	}

	var format strings.Builder
	args := []any{}
	format.WriteString("%s%-*s  ")
	args = append(args, prefix, benchmarkComparisonRankWidth, rankCell)
	if showRouting {
		format.WriteString("%-*s  ")
		args = append(args, benchmarkComparisonRouteWidth, routeLabel(row.InRouting))
	}
	format.WriteString("%-*s  %s %6s  %s  %*s")
	args = append(args,
		benchmarkModelColumnWidth, truncateBenchmarkModel(row.Model, benchmarkModelColumnWidth),
		qualityBar(row.AvgQuality), qualityCell,
		formatComparisonGrade(grade),
		benchmarkComparisonEvidWidth, fmt.Sprintf("%d/%d", row.ObservedIntents, len(canonicalExerciseIntents)))
	for _, col := range comparisonIntentColumns {
		format.WriteString("  %*s")
		args = append(args, benchmarkComparisonIntentWidth, formatIntentPercent(row.Intent, col.intent))
	}
	format.WriteString("  %*s\n")
	args = append(args, benchmarkComparisonAvgTimeWidth, formatBenchmarkAverageDuration(row.AvgLatencyMs))
	fmt.Printf(format.String(), args...)
}

// routeLabel renders the ROUTE cell value for a comparison row.
func routeLabel(inRouting bool) string {
	if inRouting {
		return "yes"
	}
	return "no"
}
