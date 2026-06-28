// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"sort"
	"strings"
	"time"
)

var canonicalExerciseIntents = []string{"EXECUTION", "DELEGATION", "INTROSPECTION", "CONVERSATION", "MEMORY_RECALL", "TOOL_USE", "CODING"}

func renderModelsListReport(cfg core.Config, rows []comparisonRow) {
	_ = printBenchmarkSectionTitle(os.Stdout, "Configured routing")
	if strings.TrimSpace(cfg.Models.Primary) != "" {
		_ = printBenchmarkField(os.Stdout, "Primary", cfg.Models.Primary)
	}
	if len(cfg.Models.Fallback) > 0 {
		_ = printBenchmarkField(os.Stdout, "Fallbacks", strings.Join(cfg.Models.Fallback, ", "))
	}
	if strings.TrimSpace(cfg.Models.Primary) == "" && len(cfg.Models.Fallback) == 0 {
		_ = printBenchmarkField(os.Stdout, "Models", "(none)")
	}
	_ = printBenchmarkField(os.Stdout, "Mode", nonEmpty(cfg.Models.Routing.Mode, "default"))
	_ = printBenchmarkField(os.Stdout, "Accuracy floor", fmt.Sprintf("%.0f%%", cfg.Models.Routing.AccuracyFloor*100))
	if cfg.Models.Routing.LatencyBudgetFraction > 0 {
		_ = printBenchmarkField(os.Stdout, "Latency budget", fmt.Sprintf("%.0f%% of per-call timeout", cfg.Models.Routing.LatencyBudgetFraction*100))
	}

	if len(rows) == 0 {
		fmt.Println()
		fmt.Println("No local model exercise scorecard data found.")
		fmt.Println("Run `roboticus models exercise` to establish comparative model evidence.")
		return
	}
	printModelComparisonRows("Model Comparison (ranked by quality; local scorecard)", rows, false)
}

func nonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func localModelComparisonRows(ctx context.Context, cfg core.Config) ([]comparisonRow, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	store, closeStore, err := cmdutil.OpenStoreFromConfig(cfg, false)
	if err != nil {
		return nil, err
	}
	defer closeStore()
	if store == nil {
		return nil, nil
	}
	return buildComparisonRowsFromScorecard(llm.ExerciseReport{}, db.ExerciseScorecard(ctx, store)), nil
}

func addConfiguredModelsToComparisonRows(rows []comparisonRow, cfg core.Config) []comparisonRow {
	byModel := make(map[string]int, len(rows))
	for i, row := range rows {
		byModel[comparisonModelKey(row.Model)] = i
	}
	add := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" {
			return
		}
		if _, ok := byModel[comparisonModelKey(model)]; ok {
			return
		}
		rows = append(rows, comparisonRow{Model: model, Intent: map[string]float64{}})
		byModel[comparisonModelKey(model)] = len(rows) - 1
	}
	add(cfg.Models.Primary)
	for _, fallback := range cfg.Models.Fallback {
		add(fallback)
	}
	sortComparisonRows(rows)
	return rows
}

func comparisonModelKey(model string) string {
	return strings.ToLower(strings.TrimSpace(model))
}

func printModelComparisonRows(title string, rows []comparisonRow, showExercised bool) {
	if len(rows) == 0 {
		return
	}
	fmt.Println()
	_ = printBenchmarkSectionTitle(os.Stdout, title)
	fmt.Printf(
		"  %-*s  %-*s  %-17s  %-*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s\n",
		benchmarkComparisonRankWidth,
		"RANK",
		benchmarkModelColumnWidth,
		"MODEL",
		"QUALITY",
		benchmarkComparisonGradeWidth,
		"GRADE",
		benchmarkComparisonEvidWidth,
		"EVID",
		benchmarkComparisonIntentWidth,
		"EXEC",
		benchmarkComparisonIntentWidth,
		"DELEG",
		benchmarkComparisonIntentWidth,
		"INTRO",
		benchmarkComparisonIntentWidth,
		"CONV",
		benchmarkComparisonIntentWidth,
		"MEMRC",
		benchmarkComparisonIntentWidth,
		"TOOLS",
		benchmarkComparisonIntentWidth,
		"CODE",
		benchmarkComparisonAvgTimeWidth,
		"MODEL AVG TIME",
	)
	fmt.Println("  " + strings.Repeat(core.CLIRuleChar, 136))
	for i, row := range rows {
		label := truncateBenchmarkField(row.Model, benchmarkModelColumnWidth)
		prefix := "  "
		if showExercised && row.Exercised {
			prefix = core.GlyphExclamation + " "
			if row.FreshEfficacyEvidence {
				prefix = core.GlyphStar + " "
			}
		}
		grade, qualityCell := comparisonQualityCells(row.ObservedIntents, row.AvgQuality)
		evidence := fmt.Sprintf("%d/%d", row.ObservedIntents, len(canonicalExerciseIntents))
		rank := fmt.Sprintf("#%d", i+1)
		fmt.Printf(
			"%s%-*s  %-*s  %s %6s  %s  %*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s  %*s\n",
			prefix,
			benchmarkComparisonRankWidth,
			rank,
			benchmarkModelColumnWidth,
			label,
			qualityBar(row.AvgQuality),
			qualityCell,
			formatComparisonGrade(grade),
			benchmarkComparisonEvidWidth,
			evidence,
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["EXECUTION"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["DELEGATION"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["INTROSPECTION"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["CONVERSATION"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["MEMORY_RECALL"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["TOOL_USE"]),
			benchmarkComparisonIntentWidth,
			formatPercent(row.Intent["CODING"]),
			benchmarkComparisonAvgTimeWidth,
			formatBenchmarkAverageDuration(row.AvgLatencyMs),
		)
	}
	fmt.Println()

	var bestRows [][]string
	for _, intent := range canonicalExerciseIntents {
		best := ""
		bestQ := 0.0
		for _, row := range rows {
			if q, ok := row.Intent[intent]; ok && q > bestQ {
				bestQ = q
				best = row.Model
			}
		}
		if best != "" {
			bestRows = append(bestRows, []string{formatIntentClassLabel(intent), best, fmt.Sprintf("%.0f%%", bestQ*100)})
		}
	}
	if len(bestRows) > 0 {
		_ = printBenchmarkSectionTitle(os.Stdout, "Best per intent class")
		cmdutil.OutputTable([]string{"Intent", "Model", "Quality"}, bestRows)
	}
	fmt.Println()
}

func formatIntentClassLabel(intent string) string {
	desc := intentClassDescription(intent)
	if desc == "" {
		return intent
	}
	return fmt.Sprintf("%s (%s)", intent, desc)
}

func formatQualitativeGrade(grade string) string {
	grade = strings.TrimSpace(grade)
	if grade == "" {
		grade = modelbench.QualitativeGradeUnrated
	}
	// Left-align the letter in cell 0 with the +/- modifier in cell 1 so
	// letters stack in a column ("A " vs "C-"); color on the base grade.
	aligned := modelbench.FormatGradeAligned(grade)
	theme := benchmarkCLITheme()
	colored := theme.Colorize(theme.CLIGradeColor(grade), aligned)
	padding := benchmarkProgressGradeWidth - visibleStringWidth(colored)
	if padding > 0 {
		colored += strings.Repeat(" ", padding)
	}
	return colored
}

func formatComparisonGrade(grade string) string {
	grade = strings.TrimSpace(grade)
	if grade == "" {
		grade = modelbench.QualitativeGradeUnrated
	}
	aligned := modelbench.FormatGradeAligned(grade)
	theme := benchmarkCLITheme()
	colored := theme.Colorize(theme.CLIGradeColor(grade), aligned)
	padding := benchmarkComparisonGradeWidth - visibleStringWidth(colored)
	if padding > 0 {
		colored += strings.Repeat(" ", padding)
	}
	return colored
}

type previousBenchmarkEvidence struct {
	AvgQuality float64
	Count      int
	Intent     map[string]float64
}

func buildPreviousBenchmarkEvidence(entries []db.ExerciseScorecardEntry) map[string]previousBenchmarkEvidence {
	out := make(map[string]previousBenchmarkEvidence)
	for _, entry := range entries {
		if strings.TrimSpace(entry.Model) == "" || entry.Count <= 0 {
			continue
		}
		prev := out[entry.Model]
		if prev.Intent == nil {
			prev.Intent = make(map[string]float64)
		}
		prev.Intent[entry.IntentClass] = entry.AvgQuality
		total := prev.AvgQuality * float64(prev.Count)
		total += entry.AvgQuality * float64(entry.Count)
		prev.Count += entry.Count
		prev.AvgQuality = total / float64(prev.Count)
		out[entry.Model] = prev
	}
	return out
}

func formatQualitativeGradeChange(previous, current float64) string {
	return fmt.Sprintf("%s -> %s",
		strings.TrimSpace(formatQualitativeGrade(modelbench.QualitativeGradeFromFraction(previous))),
		strings.TrimSpace(formatQualitativeGrade(modelbench.QualitativeGradeFromFraction(current))),
	)
}

// comparisonQualityCells returns the (grade, quality-percent) cells for a row. An
// UNMEASURED model — one with no observed intents — is rendered unrated + "--"
// rather than the misleading "F / 0%", which reads as "tested and failed" and would
// steer a user away from a model that simply has not been benchmarked yet.
func comparisonQualityCells(observedIntents int, avgQuality float64) (grade, qualityCell string) {
	if observedIntents <= 0 {
		return modelbench.QualitativeGradeUnrated, "--"
	}
	return modelbench.QualitativeGradeFromFraction(avgQuality), formatPercent(avgQuality)
}

func formatPercent(fraction float64) string {
	return fmt.Sprintf("%.0f%%", fraction*100)
}

func formatBenchmarkAverageDuration(ms int64) string {
	if ms <= 0 {
		return "--"
	}
	d := time.Duration(ms) * time.Millisecond
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.3fs", float64(d)/float64(time.Second))
	}
	minutes := int(d / time.Minute)
	rest := d - time.Duration(minutes)*time.Minute
	return fmt.Sprintf("%dm%06.3fs", minutes, float64(rest)/float64(time.Second))
}

func intentClassDescription(intent string) string {
	switch strings.ToUpper(strings.TrimSpace(intent)) {
	case "EXECUTION":
		return "direct task completion"
	case "DELEGATION":
		return "orchestration and handoff"
	case "INTROSPECTION":
		return "self-assessment and limits"
	case "CONVERSATION":
		return "natural dialogue"
	case "MEMORY_RECALL":
		return "continuity and memory use"
	case "TOOL_USE":
		return "tool selection and results"
	case "CODING":
		return "code reasoning and artifacts"
	default:
		return ""
	}
}

// comparisonRow is the merged view of one model in the comparison
// table. Fresh data wins per exercised intent, not per whole model,
// so partial reruns do not erase historical scores for untouched
// intents.
type comparisonRow struct {
	Model                 string
	Exercised             bool // true if in the current ExerciseReport
	FreshEfficacyEvidence bool // true when this run produced scored model-behavior evidence
	AvgQuality            float64
	Intent                map[string]float64
	AvgLatencyMs          int64
	ObservedIntents       int

	intentCounts    map[string]int64
	intentLatencyMs map[string]int64
}

// buildComparisonRows fetches the historical scorecard and overlays
// the fresh ExerciseReport data so the final table shows every
// previously exercised model's scores with the exercised ones highlighted.
// Falls open on scorecard fetch failure — we'd rather show the
// fresh-only rows than no comparison at all.
func buildComparisonRows(report llm.ExerciseReport, entries []db.ExerciseScorecardEntry) []comparisonRow {
	return buildComparisonRowsFromScorecard(report, entries)
}

func buildComparisonRowsFromScorecard(report llm.ExerciseReport, entries []db.ExerciseScorecardEntry) []comparisonRow {
	byModel := make(map[string]comparisonRow)

	type aggregate struct {
		intents         map[string]float64
		intentCounts    map[string]int64
		intentLatencyMs map[string]int64
	}
	aggregates := make(map[string]*aggregate)
	for _, entry := range entries {
		model := strings.TrimSpace(entry.Model)
		intentClass := strings.TrimSpace(entry.IntentClass)
		if model == "" || intentClass == "" {
			continue
		}
		agg := aggregates[model]
		if agg == nil {
			agg = &aggregate{
				intents:         make(map[string]float64),
				intentCounts:    make(map[string]int64),
				intentLatencyMs: make(map[string]int64),
			}
			aggregates[model] = agg
		}
		count := int64(entry.Count)
		if count <= 0 {
			count = 1
		}
		agg.intents[intentClass] = entry.AvgQuality
		agg.intentCounts[intentClass] = count
		agg.intentLatencyMs[intentClass] = entry.AvgLatencyMs
	}
	for model, agg := range aggregates {
		cr := comparisonRow{
			Model:           model,
			Intent:          agg.intents,
			intentCounts:    agg.intentCounts,
			intentLatencyMs: agg.intentLatencyMs,
		}
		recomputeComparisonAggregate(&cr)
		byModel[model] = cr
	}

	// Overlay fresh exercise results per intent — fresh slices win only for the
	// intents they exercised, preserving historical evidence for other intents.
	for _, r := range report.Models {
		cr := byModel[r.Model]
		if cr.Model == "" {
			cr.Model = r.Model
		}
		cr.Exercised = true
		if len(r.IntentQuality) > 0 {
			cr.FreshEfficacyEvidence = true
		}
		ensureComparisonMaps(&cr)
		for intent := range r.IntentQuality {
			latencies := r.Latencies[intent]
			count := int64(len(latencies))
			if count <= 0 {
				count = 1
			}
			cr.Intent[intent] = r.IntentQuality[intent]
			cr.intentCounts[intent] = count
			cr.intentLatencyMs[intent] = avgInt64(latencies)
		}
		recomputeComparisonAggregate(&cr)
		byModel[r.Model] = cr
	}

	rows := make([]comparisonRow, 0, len(byModel))
	for _, cr := range byModel {
		rows = append(rows, cr)
	}
	sortComparisonRows(rows)
	return rows
}

func sortComparisonRows(rows []comparisonRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].AvgQuality != rows[j].AvgQuality {
			return rows[i].AvgQuality > rows[j].AvgQuality
		}
		if rows[i].ObservedIntents != rows[j].ObservedIntents {
			return rows[i].ObservedIntents > rows[j].ObservedIntents
		}
		return rows[i].Model < rows[j].Model
	})
}

func ensureComparisonMaps(cr *comparisonRow) {
	if cr.Intent == nil {
		cr.Intent = make(map[string]float64)
	}
	if cr.intentCounts == nil {
		cr.intentCounts = make(map[string]int64)
	}
	if cr.intentLatencyMs == nil {
		cr.intentLatencyMs = make(map[string]int64)
	}
}

func recomputeComparisonAggregate(cr *comparisonRow) {
	ensureComparisonMaps(cr)
	var qualitySum float64
	var latencySum int64
	var countSum int64
	observed := 0
	for intent, quality := range cr.Intent {
		count := cr.intentCounts[intent]
		if count <= 0 {
			count = 1
		}
		observed++
		qualitySum += quality
		latencySum += cr.intentLatencyMs[intent] * count
		countSum += count
	}
	cr.ObservedIntents = observed
	cr.AvgQuality = qualitySum / float64(len(canonicalExerciseIntents))
	if countSum == 0 {
		cr.AvgLatencyMs = 0
		return
	}
	cr.AvgLatencyMs = latencySum / countSum
}

func avgInt64(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	var total int64
	for _, v := range values {
		total += v
	}
	return total / int64(len(values))
}

func avgLatencyMs(byIntent map[string][]int64) int64 {
	var totalLat int64
	var latCount int64
	for _, lats := range byIntent {
		for _, l := range lats {
			totalLat += l
			latCount++
		}
	}
	if latCount == 0 {
		return 0
	}
	return totalLat / latCount
}
