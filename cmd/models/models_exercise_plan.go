// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"fmt"
	"io"
	"os"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"strings"
)

type exerciseModelPlan struct {
	Model         string
	PromptFilters []string
}

type exercisePlanSummary struct {
	Config           *core.Config
	Plans            []exerciseModelPlan
	ModelCount       int
	TotalPromptRows  int
	Iterations       int
	TotalScoredCalls int
	IntentLabel      string
	PromptFilter     string
	WarmupMode       llm.ExerciseWarmupMode
	Flush            bool
	AllModels        bool
	MinimumQuality   float64
}

func printExercisePlanSummary(out io.Writer, summary exercisePlanSummary) {
	_, _ = fmt.Fprintln(out)
	_ = printBenchmarkSectionTitle(out, "Exercise plan")
	_ = printBenchmarkField(out, "Models", fmt.Sprintf("%d", summary.ModelCount))
	_ = printBenchmarkField(out, "Calls", fmt.Sprintf("%d prompt rows × %d iteration(s) = %d scored calls", summary.TotalPromptRows, summary.Iterations, summary.TotalScoredCalls))
	_ = printBenchmarkField(out, "Timeouts", formatExerciseTimeoutScale())
	if strings.TrimSpace(summary.IntentLabel) != "" {
		_ = printBenchmarkField(out, "Intent filter", summary.IntentLabel)
	}
	if strings.TrimSpace(summary.PromptFilter) != "" {
		_ = printBenchmarkField(out, "Prompt filter", summary.PromptFilter)
	}
	if summary.WarmupMode != "" && summary.WarmupMode != llm.ExerciseWarmupAuto {
		_ = printBenchmarkField(out, "Warm-up mode", string(summary.WarmupMode))
	}
	if summary.Flush && summary.AllModels {
		_ = printBenchmarkField(out, "Flush", "quality scores will be flushed before exercising")
	}
	if summary.MinimumQuality > 0 {
		_ = printBenchmarkField(out, "Min quality", fmt.Sprintf("%.0f%%; models below this will be flagged", summary.MinimumQuality*100))
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, formatExerciseModelPlanHeader())
	_, _ = fmt.Fprintln(out, formatExerciseModelPlanSeparator())
	for _, plan := range summary.Plans {
		_, _ = fmt.Fprintln(out, formatExerciseModelPlanLine(summary.Config, plan))
	}
	_, _ = fmt.Fprintln(out)
}

func renderMediaBenchmarkReport(out io.Writer, report *modelbench.MediaBenchmarkReport) error {
	if report == nil {
		return fmt.Errorf("media benchmark report is required")
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if err := printBenchmarkSectionTitle(out, "Media benchmark"); err != nil {
		return err
	}
	rows := make([][]string, 0, len(report.Results))
	for _, result := range report.Results {
		state := benchmarkStatusPass
		if result.State != modelbench.MediaBenchmarkStatePass {
			state = benchmarkStatusFail
		}
		rows = append(rows, []string{
			string(result.Family),
			state,
			result.FailureClass,
			fmt.Sprintf("%.2f", result.Quality),
			result.Grade,
			fmt.Sprintf("%dms", result.MediaServiceLatencyMs),
			formatOptionalMillis(result.LLMLatencyMs),
			fmt.Sprintf("%dms", result.TotalLatencyMs),
			mediaBenchmarkEvidenceSummary(result),
		})
	}
	_, err := fmt.Fprintln(out, benchmarkCLITheme().CLITable("    ", []core.CLITableColumn{
		{Header: "FAMILY"},
		{Header: "STATE"},
		{Header: "DETAIL"},
		{Header: "Q", Align: core.CLIAlignRight},
		{Header: "G", Align: core.CLIAlignRight},
		{Header: "MEDIA", Align: core.CLIAlignRight},
		{Header: "LLM", Align: core.CLIAlignRight},
		{Header: "TOTAL", Align: core.CLIAlignRight},
		{Header: "EVIDENCE"},
	}, rows))
	return err
}

func formatOptionalMillis(value int64) string {
	if value <= 0 {
		return "-"
	}
	return fmt.Sprintf("%dms", value)
}

func mediaBenchmarkEvidenceSummary(result modelbench.MediaBenchmarkResult) string {
	switch result.Family {
	case modelbench.MediaBenchmarkSTT:
		return strings.TrimSpace(result.Transcript)
	case modelbench.MediaBenchmarkTTS:
		return fmt.Sprintf("%s %d bytes", result.VoiceID, result.AudioBytes)
	case modelbench.MediaBenchmarkCamera:
		return strings.TrimSpace(fmt.Sprintf("%s %s %d bytes", result.DeviceID, result.MediaType, result.SizeBytes))
	case modelbench.MediaBenchmarkVideo:
		return fmt.Sprintf("%d frame(s), %d bytes", result.FrameCount, result.SizeBytes)
	case modelbench.MediaBenchmarkVisionPreprocess:
		return strings.TrimSpace(result.Route + " " + result.Description)
	case modelbench.MediaBenchmarkEndToEndMediaTurn:
		return strings.TrimSpace(result.Route + " " + result.Description)
	default:
		return result.Detail
	}
}

func formatExerciseModelPlanHeader() string {
	header := fmt.Sprintf(
		"%-*s  %-*s  %*s  %s",
		benchmarkPlanModelWidth,
		"MODEL",
		benchmarkPlanRouteWidth,
		"ROUTE",
		benchmarkPlanRowsWidth,
		"ROWS",
		"BASE TIMEOUT",
	)
	return fmt.Sprintf(
		"%s%s",
		benchmarkFieldIndent,
		benchmarkCLITheme().CLIMuted(header),
	)
}

func formatExerciseModelPlanSeparator() string {
	header := formatExerciseModelPlanHeader()
	return benchmarkFieldIndent + benchmarkCLITheme().CLIRule(visibleStringWidth(strings.TrimPrefix(header, benchmarkFieldIndent)))
}

func formatExerciseModelPlanLine(cfg *core.Config, plan exerciseModelPlan) string {
	label := "local"
	if !llm.ExerciseModelIsLocal(cfg, plan.Model) {
		label = "cloud"
	}
	return fmt.Sprintf(
		"%s%-*s  %-*s  %*d  %s",
		benchmarkFieldIndent,
		benchmarkPlanModelWidth,
		truncateBenchmarkField(plan.Model, benchmarkPlanModelWidth),
		benchmarkPlanRouteWidth,
		label,
		benchmarkPlanRowsWidth,
		len(plan.PromptFilters),
		llm.ExerciseModelTimeout(cfg, plan.Model),
	)
}

func formatExerciseTimeoutScale() string {
	return "C0/C1 base; C2 1.5×; C3 2×; C4 2.5×; cold warm-up 2×; warm-transition base"
}

// resolveExerciseModelList is retained for tests and legacy call sites that
// only need the model names. New benchmark execution should use
// resolveExercisePlan so partial baselines can resume at row granularity.
func resolveExerciseModelList(ctx context.Context, cfg core.Config, store *db.Store, args []string, newOnly bool) ([]string, error) {
	plans, err := resolveExercisePlan(ctx, cfg, store, args, newOnly, nil, "")
	if err != nil {
		return nil, err
	}
	return exercisePlanModels(plans), nil
}

// resolveExercisePlan turns the CLI args + flags into the final resumable
// model/prompt-row execution plan. Rules:
//   - Explicit args → use those verbatim.
//   - No args → enumerate every configured model (primary + fallbacks).
//   - --new-only only applies when no args are given (explicit args
//     are the operator's expressed intent; --new-only filtering
//     against them would be surprising).
func resolveExercisePlan(ctx context.Context, cfg core.Config, store *db.Store, args []string, newOnly bool, intentFilter *llm.IntentClass, promptFilter string) ([]exerciseModelPlan, error) {
	selectors, err := selectedExercisePromptSelectors(intentFilter, promptFilter)
	if err != nil {
		return nil, err
	}
	if len(args) > 0 {
		return exercisePlansForModels(args, selectors), nil
	}

	var configured []string
	if strings.TrimSpace(cfg.Models.Primary) != "" {
		configured = append(configured, cfg.Models.Primary)
	}
	for _, fallback := range cfg.Models.Fallback {
		if strings.TrimSpace(fallback) != "" {
			configured = append(configured, fallback)
		}
	}

	if !newOnly {
		return exercisePlansForModels(configured, selectors), nil
	}

	coverage := exercisePromptAttemptCoverageByModel(ctx, store)
	plans := make([]exerciseModelPlan, 0, len(configured))
	for _, m := range configured {
		covered := coveredPromptSelectors(coverage, m)
		missing := missingExerciseSelectors(selectors, covered)
		switch {
		case len(missing) == 0:
			_ = printBenchmarkField(os.Stdout, "Skipping", fmt.Sprintf("%s (%d/%d prompt rows already attempted)", m, len(selectors), len(selectors)))
			continue
		case len(missing) < len(selectors):
			_ = printBenchmarkField(os.Stdout, "Resuming", fmt.Sprintf("%s (%d/%d prompt rows already attempted; %d remaining)", m, len(selectors)-len(missing), len(selectors), len(missing)))
		}
		plans = append(plans, exerciseModelPlan{Model: m, PromptFilters: missing})
	}
	return plans, nil
}

func selectedExercisePromptSelectors(intentFilter *llm.IntentClass, promptFilter string) ([]string, error) {
	if strings.TrimSpace(promptFilter) != "" {
		intent, complexity, err := llm.ParseExerciseRowSelector(promptFilter)
		if err != nil {
			return nil, err
		}
		return []string{exercisePromptSelector(intent, complexity)}, nil
	}
	selectors := make([]string, 0, len(llm.ExerciseMatrix))
	for _, prompt := range llm.ExerciseMatrix {
		if intentFilter != nil && prompt.Intent != *intentFilter {
			continue
		}
		selectors = append(selectors, exercisePromptSelector(prompt.Intent, prompt.Complexity))
	}
	return selectors, nil
}

func exercisePlansForModels(models []string, selectors []string) []exerciseModelPlan {
	plans := make([]exerciseModelPlan, 0, len(models))
	for _, model := range models {
		plans = append(plans, exerciseModelPlan{
			Model:         model,
			PromptFilters: append([]string(nil), selectors...),
		})
	}
	return plans
}

func exercisePlanModels(plans []exerciseModelPlan) []string {
	models := make([]string, 0, len(plans))
	for _, plan := range plans {
		models = append(models, plan.Model)
	}
	return models
}

func exercisePlanPromptRows(plans []exerciseModelPlan) int {
	total := 0
	for _, plan := range plans {
		total += len(plan.PromptFilters)
	}
	return total
}

func exercisePromptAttemptCoverageByModel(ctx context.Context, store *db.Store) map[string]map[string]bool {
	canonicalRows := make(map[string]string, len(llm.ExerciseMatrix))
	for _, prompt := range llm.ExerciseMatrix {
		key := exercisePromptCoverageKey(prompt.Intent.String(), prompt.Complexity.String(), prompt.Prompt)
		canonicalRows[key] = exercisePromptSelector(prompt.Intent, prompt.Complexity)
	}
	coverage := make(map[string]map[string]bool)
	for _, row := range db.ExerciseAttemptedPromptRows(ctx, store) {
		selector, ok := canonicalRows[exercisePromptCoverageKey(row.IntentClass, row.Complexity, row.Prompt)]
		if !ok {
			continue
		}
		if coverage[row.Model] == nil {
			coverage[row.Model] = make(map[string]bool)
		}
		coverage[row.Model][selector] = true
	}
	return coverage
}

func exercisePromptCoverageKey(intentClass, complexity, prompt string) string {
	return strings.ToUpper(strings.TrimSpace(intentClass)) + "\x00" +
		strings.ToLower(strings.TrimSpace(complexity)) + "\x00" +
		strings.TrimSpace(prompt)
}

func coveredPromptSelectors(coverage map[string]map[string]bool, model string) map[string]bool {
	out := make(map[string]bool)
	for selector := range coverage[model] {
		out[selector] = true
	}
	bare := model
	if idx := strings.Index(model, "/"); idx >= 0 {
		bare = model[idx+1:]
	}
	for selector := range coverage[bare] {
		out[selector] = true
	}
	return out
}

func missingExerciseSelectors(selectors []string, covered map[string]bool) []string {
	missing := make([]string, 0, len(selectors))
	for _, selector := range selectors {
		if !covered[selector] {
			missing = append(missing, selector)
		}
	}
	return missing
}

func exercisePromptSelector(intent llm.IntentClass, complexity llm.ComplexityLevel) string {
	return fmt.Sprintf("%s:C%d", intent.String(), complexity)
}
