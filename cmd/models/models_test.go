package models

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func TestModelsListCmd_NoLocalScorecardDoesNotRequireAPI(t *testing.T) {
	withModelsListConfig(t, filepath.Join(t.TempDir(), "missing.db"))

	out := captureStdout(t, func() {
		err := modelsListCmd.RunE(modelsListCmd, nil)
		if err != nil {
			t.Fatalf("models list no scorecard: %v", err)
		}
	})
	for _, want := range []string{
		"Configured routing",
		"Model Comparison",
		"openrouter/openai/gpt-4o-mini",
		"ollama/gemma4",
		"0/7",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestModelsListCmd_RendersLocalScorecardWithoutAPI(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "scorecard.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open temp scorecard db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := db.InsertBaselineRun(context.Background(), store, db.BaselineRunRow{
		RunID:      "run-list",
		Initiator:  "test",
		Status:     "completed",
		ModelCount: 1,
		Models:     []string{"openrouter/openai/gpt-4o-mini"},
		Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	if err := db.InsertExerciseResult(context.Background(), store, db.ExerciseResultRow{
		ID:           "row-tool",
		RunID:        "run-list",
		Model:        "openrouter/openai/gpt-4o-mini",
		IntentClass:  "TOOL_USE",
		Complexity:   "trivial",
		Prompt:       "2+2",
		Content:      "4",
		Quality:      0.84,
		LatencyMs:    1200,
		PhaseTimings: `{"total_ms":1200,"model_inference_ms":800}`,
		Passed:       true,
		ResultClass:  string(llm.ExerciseOutcomeCleanPass),
	}); err != nil {
		t.Fatalf("InsertExerciseResult: %v", err)
	}
	withModelsListConfig(t, dbPath)

	out := captureStdout(t, func() {
		err := modelsListCmd.RunE(modelsListCmd, nil)
		if err != nil {
			t.Fatalf("models list local scorecard: %v", err)
		}
	})
	for _, want := range []string{
		"Model Comparison",
		"openrouter/openai/gpt-4o-mini",
		"EVID",
		"GRADE",
		"MODEL AVG TIME",
		"1/7",
		"12%",
		"F",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestRenderMediaBenchmarkReportShowsAllFamiliesAndEvidence(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	report, err := modelbench.RunFixtureMediaBenchmarks(context.Background(), nil)
	if err != nil {
		t.Fatalf("RunFixtureMediaBenchmarks: %v", err)
	}
	var out bytes.Buffer
	if err := renderMediaBenchmarkReport(&out, report); err != nil {
		t.Fatalf("renderMediaBenchmarkReport: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"Media benchmark",
		"FAMILY",
		"MEDIA",
		"stt",
		"tts",
		"vision_preprocessing",
		"camera",
		"video",
		"end_to_end_media_turn",
		"roboticus media benchmark fixture transcript",
		"fixture/vision",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("media benchmark output missing %q:\n%s", want, got)
		}
	}
}

func TestWrapExerciseField(t *testing.T) {
	lines := wrapExerciseField("alpha beta gamma delta", 12)
	want := []string{"alpha beta", "gamma delta"}
	if fmt.Sprint(lines) != fmt.Sprint(want) {
		t.Fatalf("wrapped lines = %#v, want %#v", lines, want)
	}
}

func TestFormatPromptProgressPrefixAlignsScoreFields(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	quality := 0.84
	passLatency := promptLatencyColumns{LLM: "1.2s", Roboticus: "0.0s", Total: "1.2s"}
	failLatency := promptLatencyColumns{LLM: "30.0s", Roboticus: "0.0s", Total: "30.0s"}
	pass := formatPromptProgressPrefix(benchmarkStatusPass, "", &quality, passLatency)
	fail := formatPromptProgressPrefix(benchmarkStatusFail, "llm timeout", nil, failLatency)

	for _, want := range []string{"PASS", "0.84", "B-", "1.2s", "0.0s"} {
		if !strings.Contains(pass, want) {
			t.Fatalf("pass prefix missing %q: %q", want, pass)
		}
	}
	if strings.Contains(pass, "clean pass") {
		t.Fatalf("clean pass detail should be suppressed as redundant: %q", pass)
	}
	if strings.Contains(pass, "unknown") {
		t.Fatalf("blank pass detail should not render as unknown: %q", pass)
	}
	for _, want := range []string{"FAIL", "llm timeout", "--", "30.0s", "0.0s"} {
		if !strings.Contains(fail, want) {
			t.Fatalf("fail prefix missing %q: %q", want, fail)
		}
	}
	if strings.Contains(pass, "Q=") || strings.Contains(pass, "G=") || strings.Contains(fail, "Q=") || strings.Contains(fail, "G=") {
		t.Fatalf("progress rows should not repeat Q=/G= labels after headers:\n%q\n%q", pass, fail)
	}
	if len(pass) != len(fail) {
		t.Fatalf("prefix widths not aligned:\n%q (%d)\n%q (%d)", pass, len(pass), fail, len(fail))
	}
}

func TestRenderPromptProgressWrapsFailureDetails(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	out := captureStdout(t, func() {
		renderPromptProgress(llm.PromptOutcome{
			OutcomeClass: llm.ExerciseOutcomeInvalidRequest,
			LatencyMs:    1200,
			Err: errors.New(`llm error: all providers failed: provider test returned 400: ` +
				strings.Repeat("invalid request detail ", 12)),
		})
	})

	if !strings.Contains(out, "FAIL") || !strings.Contains(out, "invalid request detail") {
		t.Fatalf("failure detail was not rendered:\n%s", out)
	}
	prefix := formatPromptProgressPrefix(benchmarkStatusFail, formatOutcomeClass(llm.ExerciseOutcomeInvalidRequest), nil, formatPromptLatency(llm.PromptOutcome{LatencyMs: 1200}))
	wantContinuation := "\n" + strings.Repeat(" ", visibleStringWidth(prefix)+len(benchmarkResponseSeparator))
	if !strings.Contains(out, wantContinuation) {
		t.Fatalf("failure detail was not field-wrapped under the owning row:\n%s", out)
	}
	if strings.Contains(out, "all providers failed") {
		t.Fatalf("failure detail leaked wrapper chain:\n%s", out)
	}
}

func TestPrintPromptProgressWrapsResponseUnderResponseColumn(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	quality := 0.86
	prefix := formatPromptProgressPrefix(benchmarkStatusPass, "", &quality, formatPromptLatency(llm.PromptOutcome{LatencyMs: 5900, ModelLatencyMs: 5900}))
	rowPrefixWidth := 28
	t.Setenv("COLUMNS", fmt.Sprintf("%d", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator)+32))
	out := captureStdout(t, func() {
		printPromptProgressWithResponse(rowPrefixWidth, prefix, strings.Repeat("wrapped response ", 20), "")
	})
	wantContinuation := "\n" + strings.Repeat(" ", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator))
	if !strings.Contains(out, wantContinuation) {
		t.Fatalf("response continuation did not align under response column:\n%s", out)
	}
}

func TestPrintPromptProgressWrapsSuffixInsideResponseColumn(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	quality := 0.49
	prefix := formatPromptProgressPrefix(benchmarkStatusFail, "quality fail", &quality, formatPromptLatency(llm.PromptOutcome{LatencyMs: 95600, ModelLatencyMs: 95300}))
	rowPrefixWidth := 28
	availableResponseWidth := 34
	t.Setenv("COLUMNS", fmt.Sprintf("%d", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator)+availableResponseWidth))
	out := captureStdout(t, func() {
		printPromptProgressWithResponse(rowPrefixWidth, prefix, strings.Repeat("response text ", 12), "  [state: model missing]")
	})
	if !strings.Contains(out, "[state:") || !strings.Contains(out, "model missing]") {
		t.Fatalf("suffix was not rendered:\n%s", out)
	}
	wantContinuation := strings.Repeat(" ", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator))
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected wrapped response lines:\n%s", out)
	}
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, wantContinuation) {
			t.Fatalf("response suffix/continuation escaped response column:\n%s", out)
		}
	}
}

func TestPrintPromptProgressRendersSuffixAsResponseWhenPreviewEmpty(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	prefix := formatPromptProgressPrefix(benchmarkStatusFail, "quality fail", nil, formatPromptLatency(llm.PromptOutcome{LatencyMs: 1200}))
	out := captureStdout(t, func() {
		printPromptProgressWithResponse(0, prefix, "", "  [state: model missing]")
	})
	if !strings.Contains(out, benchmarkResponseSeparator+"[state: model missing]") {
		t.Fatalf("empty preview suffix should render as response-column content:\n%s", out)
	}
}

func TestPrintPromptProgressHardWrapsLongResponseTokens(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	quality := 0.86
	prefix := formatPromptProgressPrefix(benchmarkStatusPass, "", &quality, formatPromptLatency(llm.PromptOutcome{LatencyMs: 5900, ModelLatencyMs: 5900}))
	rowPrefixWidth := 28
	t.Setenv("COLUMNS", fmt.Sprintf("%d", rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator)+30))
	out := captureStdout(t, func() {
		printPromptProgressWithResponse(rowPrefixWidth, prefix, strings.Repeat("x", 80), "")
	})
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if visibleStringWidth(line) > rowPrefixWidth+visibleStringWidth(prefix)+len(benchmarkResponseSeparator)+benchmarkMinResponseWidth {
			t.Fatalf("response line escaped its column width:\n%s", out)
		}
	}
}

func TestFormatPromptLatencyBreaksOutFrameworkTime(t *testing.T) {
	got := formatPromptLatency(llm.PromptOutcome{LatencyMs: 10900, ModelLatencyMs: 10800})
	want := promptLatencyColumns{LLM: "10.8s", Roboticus: "0.1s", Total: "10.9s"}
	if got != want {
		t.Fatalf("latency columns = %#v, want %#v", got, want)
	}
}

func TestRenderPromptProgressHeaderNamesLatencyAndResponseColumns(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	out := captureStdout(t, func() { renderPromptProgressHeader(135) })
	for _, want := range []string{"ROW", "PROMPT", "STATE", "DETAIL", "LLM", "ROBOTICUS", "TOTAL", "RESPONSE"} {
		if !strings.Contains(out, want) {
			t.Fatalf("progress header missing %q:\n%s", want, out)
		}
	}
}

func TestPrintBenchmarkSectionTitleSeparatesHeaderFromContent(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	var out bytes.Buffer
	if err := printBenchmarkSectionTitle(&out, "Exercise plan"); err != nil {
		t.Fatalf("printBenchmarkSectionTitle: %v", err)
	}
	if got := out.String(); got != "  ▌ Exercise plan\n\n" {
		t.Fatalf("section title = %q, want header plus blank line", got)
	}
}

func TestExerciseTimingSectionsUseSharedSectionStyle(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	latencyOut := captureStdout(t, func() {
		printLatencyScorecard(map[string][]int64{"TOOL_USE": {95000}})
	})
	phaseOut := captureStdout(t, func() {
		printPhaseLatencyScorecard(map[string][]int64{"MODEL_INFERENCE": {95000}})
	})
	for name, out := range map[string]string{
		"latency": latencyOut,
		"phase":   phaseOut,
	} {
		if strings.Contains(out, "    ▌") {
			t.Fatalf("%s section used deeper bespoke indentation:\n%s", name, out)
		}
		if !strings.Contains(out, "  ▌ ") || !strings.Contains(out, "\n\n    Metric") {
			t.Fatalf("%s section missing shared title style or blank line before table:\n%s", name, out)
		}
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
		printModelComparisonRows("Model Comparison", rows, false)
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

func withModelsListConfig(t *testing.T, dbPath string) {
	t.Helper()
	oldDB := viper.GetString("database.path")
	oldPrimary := viper.GetString("models.primary")
	oldFallbacks := viper.GetStringSlice("models.fallbacks")
	oldProvidersFile := viper.GetString("providers_file")
	oldPort := viper.GetInt("server.port")
	viper.Set("database.path", dbPath)
	viper.Set("models.primary", "openrouter/openai/gpt-4o-mini")
	viper.Set("models.fallbacks", []string{"ollama/gemma4"})
	viper.Set("providers_file", filepath.Join(t.TempDir(), "providers.toml"))
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("models.primary", oldPrimary)
		viper.Set("models.fallbacks", oldFallbacks)
		viper.Set("providers_file", oldProvidersFile)
		viper.Set("server.port", oldPort)
	})
}

func testModelsConfig(primary string, fallbacks []string) core.Config {
	cfg := core.DefaultConfig()
	cfg.Models.Primary = primary
	cfg.Models.Fallback = fallbacks
	return cfg
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = write
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, read)
		close(done)
	}()
	defer func() {
		os.Stdout = original
		_ = read.Close()
	}()
	fn()
	_ = write.Close()
	<-done
	return buf.String()
}

func TestModelsDiagnosticsCmd_UsesLocalConfigWithoutAPI(t *testing.T) {
	withModelsListConfig(t, filepath.Join(t.TempDir(), "missing.db"))

	out := captureStdout(t, func() {
		if err := modelsDiagnosticsCmd.RunE(modelsDiagnosticsCmd, nil); err != nil {
			t.Fatalf("models diagnostics local config: %v", err)
		}
	})
	if !strings.Contains(out, `"routing_mode": "auto"`) {
		t.Fatalf("diagnostics output missing local routing config:\n%s", out)
	}
}

func TestResolveExerciseModelList_NewOnlyExercisesAllZeroRows(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exercise.db"))
	if err != nil {
		t.Fatalf("open exercise db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := db.InsertBaselineRun(context.Background(), store, db.BaselineRunRow{
		RunID:      "run-proven",
		Initiator:  "test",
		Status:     "completed",
		ModelCount: 1,
		Models:     []string{"ollama/proven"},
		Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	for i, prompt := range llm.ExerciseMatrix {
		if err := db.InsertExerciseResult(context.Background(), store, db.ExerciseResultRow{
			ID:          fmt.Sprintf("row-proven-%d", i),
			RunID:       "run-proven",
			Model:       "ollama/proven",
			IntentClass: prompt.Intent.String(),
			Complexity:  prompt.Complexity.String(),
			Prompt:      prompt.Prompt,
			Content:     "4",
			Quality:     0.86,
			LatencyMs:   1200,
			Passed:      true,
			ResultClass: string(llm.ExerciseOutcomeCleanPass),
		}); err != nil {
			t.Fatalf("InsertExerciseResult: %v", err)
		}
	}

	models, err := resolveExerciseModelList(context.Background(), testModelsConfig("ollama/all-zero", []string{"ollama/proven"}), store, nil, true)
	if err != nil {
		t.Fatalf("resolveExerciseModelList: %v", err)
	}
	if len(models) != 1 || models[0] != "ollama/all-zero" {
		t.Fatalf("models = %#v, want only all-zero model re-exercised", models)
	}
}

func TestResolveExercisePlan_NewOnlyResumesMissingPromptRows(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exercise.db"))
	if err != nil {
		t.Fatalf("open exercise db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := db.InsertBaselineRun(context.Background(), store, db.BaselineRunRow{
		RunID:      "run-partial",
		Initiator:  "test",
		Status:     "canceled",
		ModelCount: 1,
		Models:     []string{"ollama/qwen32b-tq"},
		Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	completedRows := []llm.ExercisePrompt{llm.ExerciseMatrix[0], llm.ExerciseMatrix[1]}
	for i, prompt := range completedRows {
		if err := db.InsertExerciseResult(context.Background(), store, db.ExerciseResultRow{
			ID:          fmt.Sprintf("row-partial-%d", i),
			RunID:       "run-partial",
			Model:       "ollama/qwen32b-tq",
			IntentClass: prompt.Intent.String(),
			Complexity:  prompt.Complexity.String(),
			Prompt:      prompt.Prompt,
			Content:     "ok",
			Quality:     0.83,
			LatencyMs:   1200,
			Passed:      true,
			ResultClass: string(llm.ExerciseOutcomeCleanPass),
		}); err != nil {
			t.Fatalf("InsertExerciseResult: %v", err)
		}
	}

	plans, err := resolveExercisePlan(context.Background(), testModelsConfig("ollama/qwen32b-tq", nil), store, nil, true, nil, "")
	if err != nil {
		t.Fatalf("resolveExercisePlan: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("plans = %#v, want one partial model plan", plans)
	}
	if plans[0].Model != "ollama/qwen32b-tq" {
		t.Fatalf("model = %q", plans[0].Model)
	}
	if got, want := len(plans[0].PromptFilters), len(llm.ExerciseMatrix)-2; got != want {
		t.Fatalf("remaining rows = %d, want %d", got, want)
	}
	for _, selector := range plans[0].PromptFilters {
		if selector == "EXECUTION:C0" || selector == "DELEGATION:C0" {
			t.Fatalf("completed selector %s should not be resumed", selector)
		}
	}
}

func TestResolveExercisePlan_NewOnlySkipsClassifiedFailures(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exercise.db"))
	if err != nil {
		t.Fatalf("open exercise db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := db.InsertBaselineRun(context.Background(), store, db.BaselineRunRow{
		RunID:      "run-classified",
		Initiator:  "test",
		Status:     "canceled",
		ModelCount: 1,
		Models:     []string{"ollama/qwen32b-tq"},
		Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	classifiedFailure := llm.ExerciseMatrix[0]
	allZeroPlaceholder := llm.ExerciseMatrix[1]
	if err := db.InsertExerciseResult(context.Background(), store, db.ExerciseResultRow{
		ID:          "row-classified-failure",
		RunID:       "run-classified",
		Model:       "ollama/qwen32b-tq",
		IntentClass: classifiedFailure.Intent.String(),
		Complexity:  classifiedFailure.Complexity.String(),
		Prompt:      classifiedFailure.Prompt,
		Quality:     0,
		LatencyMs:   300000,
		Passed:      false,
		ResultClass: string(llm.ExerciseOutcomeProviderTimeout),
		ErrorMsg:    "timeout after 5m0s",
	}); err != nil {
		t.Fatalf("InsertExerciseResult classified failure: %v", err)
	}
	if err := db.InsertExerciseResult(context.Background(), store, db.ExerciseResultRow{
		ID:          "row-all-zero",
		RunID:       "run-classified",
		Model:       "ollama/qwen32b-tq",
		IntentClass: allZeroPlaceholder.Intent.String(),
		Complexity:  allZeroPlaceholder.Complexity.String(),
		Prompt:      allZeroPlaceholder.Prompt,
		Quality:     0,
		LatencyMs:   0,
		Passed:      false,
	}); err != nil {
		t.Fatalf("InsertExerciseResult all-zero placeholder: %v", err)
	}

	plans, err := resolveExercisePlan(context.Background(), testModelsConfig("ollama/qwen32b-tq", nil), store, nil, true, nil, "")
	if err != nil {
		t.Fatalf("resolveExercisePlan: %v", err)
	}
	if len(plans) != 1 {
		t.Fatalf("plans = %#v, want one partial model plan", plans)
	}
	for _, selector := range plans[0].PromptFilters {
		if selector == "EXECUTION:C0" {
			t.Fatalf("classified failure selector %s should not be new-only resumed", selector)
		}
	}
	foundPlaceholder := false
	for _, selector := range plans[0].PromptFilters {
		if selector == "DELEGATION:C0" {
			foundPlaceholder = true
		}
	}
	if !foundPlaceholder {
		t.Fatal("all-zero placeholder selector DELEGATION:C0 should be resumed")
	}
}

func TestModelsExercise_DoesNotUseAgentMessageAPILoopback(t *testing.T) {
	data, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(data)
	for _, banned := range []string{
		`APIPostSlow("/api/agent/message"`,
		`APIPost("/api/agent/message"`,
		"cliPromptSender",
		"cliWarmupSender",
	} {
		if strings.Contains(src, banned) {
			t.Fatalf("models exercise retained API loopback marker %q", banned)
		}
	}
	for _, want := range []string{
		"daemon.NewBenchmarkRuntime",
		"modelbench.PipelinePromptSender",
		"modelbench.PipelineWarmupSender",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("models exercise missing direct pipeline marker %q", want)
		}
	}
}

func TestModelsRescore_DoesNotUseExerciseRescoreAPILoopback(t *testing.T) {
	data, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(data)
	if strings.Contains(src, `APIPost("/api/models/exercise/rescore"`) {
		t.Fatal("models rescore retained API loopback to /api/models/exercise/rescore")
	}
	if !strings.Contains(src, "modelbench.RescoreExerciseResults") {
		t.Fatal("models rescore missing direct benchmark rescore service call")
	}
}

func TestModelsDiagnostics_DoesNotUseRoutingDiagnosticsAPILoopback(t *testing.T) {
	data, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(data)
	if strings.Contains(src, `APIGet("/api/models/routing-diagnostics"`) {
		t.Fatal("models diagnostics retained API loopback to /api/models/routing-diagnostics")
	}
	if !strings.Contains(src, "localRoutingDiagnostics") {
		t.Fatal("models diagnostics missing local routing diagnostics seam")
	}
}

func TestLocalRoutingDiagnostics_UsesTestContext(t *testing.T) {
	cfg := testModelsConfig("openrouter/openai/gpt-4o-mini", []string{"ollama/gemma4"})
	cfg.Database.Path = filepath.Join(t.TempDir(), "missing.db")

	got := localRoutingDiagnostics(t.Context(), cfg)
	if got["config"] == nil {
		t.Fatalf("routing diagnostics missing config payload: %#v", got)
	}
}

func TestModelsScanSuggest_DoNotUseConfigAPILoopback(t *testing.T) {
	data, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(data)
	for _, banned := range []string{
		`APIGet("/api/config"`,
		`APIPut("/api/config"`,
		`"/api/models/available`,
	} {
		if strings.Contains(src, banned) {
			t.Fatalf("models scan/suggest retained API loopback marker %q", banned)
		}
	}
	for _, want := range []string{
		"providerURLsFromCore",
		"core.ApplyConfigPatch",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("models scan/suggest missing local config marker %q", want)
		}
	}
}

func TestModelsSuggest_DoesNotDescribeUnpricedCloudProvidersAsFree(t *testing.T) {
	data, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(data)
	for _, banned := range []string{
		`costLabel := "Free"`,
		`costLabel := "free"`,
	} {
		if strings.Contains(src, banned) {
			t.Fatalf("models suggest can still label unpriced cloud providers as free via %q", banned)
		}
	}
	for _, want := range []string{
		`costLabel := "unpriced"`,
		`costLabel = "free local"`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("models suggest missing conservative cost label marker %q", want)
		}
	}
}

func TestModelsReset_DoesNotUseModelsResetAPILoopback(t *testing.T) {
	data, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(data)
	if strings.Contains(src, `APIPost("/api/models/reset"`) {
		t.Fatal("models reset retained API loopback to /api/models/reset")
	}
	if !strings.Contains(src, "resetExerciseScorecard") {
		t.Fatal("models reset missing local persisted scorecard reset seam")
	}
}

func TestResetExerciseScorecardClearsModelRows(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "reset-scorecard.db"))
	if err != nil {
		t.Fatalf("open temp db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{RunID: "run-a", Models: []string{"model-a"}, Status: "completed"}); err != nil {
		t.Fatalf("InsertBaselineRun run-a: %v", err)
	}
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{RunID: "run-b", Models: []string{"model-b"}, Status: "completed"}); err != nil {
		t.Fatalf("InsertBaselineRun run-b: %v", err)
	}
	for _, row := range []db.ExerciseResultRow{
		{ID: "row-a", RunID: "run-a", Model: "model-a", IntentClass: "EXECUTION", Complexity: "trivial", Prompt: "a"},
		{ID: "row-b", RunID: "run-b", Model: "model-b", IntentClass: "EXECUTION", Complexity: "trivial", Prompt: "b"},
	} {
		if err := db.InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	cleared, err := resetExerciseScorecard(ctx, store, "model-a")
	if err != nil {
		t.Fatalf("resetExerciseScorecard(model-a): %v", err)
	}
	if cleared != 1 {
		t.Fatalf("cleared = %d, want 1", cleared)
	}
	var remaining int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM exercise_results WHERE model = 'model-b'`).Scan(&remaining); err != nil {
		t.Fatalf("count model-b rows: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("remaining model-b rows = %d, want 1", remaining)
	}
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM baseline_runs WHERE run_id = 'run-a'`).Scan(&remaining); err != nil {
		t.Fatalf("count run-a rows: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("orphaned run-a baseline rows = %d, want 0", remaining)
	}
}

func TestSuppressBenchmarkLogsDisablesFrameworkLogs(t *testing.T) {
	previous := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	restore := suppressBenchmarkFrameworkLogs()
	if got := zerolog.GlobalLevel(); got != zerolog.Disabled {
		restore()
		zerolog.SetGlobalLevel(previous)
		t.Fatalf("global log level = %s, want disabled", got)
	}
	restore()
	if got := zerolog.GlobalLevel(); got != zerolog.InfoLevel {
		zerolog.SetGlobalLevel(previous)
		t.Fatalf("restored log level = %s, want info", got)
	}
	zerolog.SetGlobalLevel(previous)
}

func TestModelsExerciseSuppressesLogsBeforeConfigLoad(t *testing.T) {
	source, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(source)
	cmdIdx := strings.Index(src, "var modelsExerciseCmd = &cobra.Command")
	if cmdIdx < 0 {
		t.Fatal("models.go missing modelsExerciseCmd")
	}
	cmdSource := src[cmdIdx:]
	suppressIdx := strings.Index(cmdSource, "restoreLogLevel := suppressBenchmarkFrameworkLogs()")
	loadIdx := strings.Index(cmdSource, "cfg, err := cmdutil.LoadConfig()")
	if suppressIdx < 0 {
		t.Fatal("models exercise missing benchmark log suppression")
	}
	if loadIdx < 0 {
		t.Fatal("models exercise missing config load")
	}
	if suppressIdx > loadIdx {
		t.Fatalf("benchmark log suppression starts after config load: suppress=%d load=%d", suppressIdx, loadIdx)
	}
}

func TestModelsExerciseRequiresQuiescencePromptBeforeConfigLoad(t *testing.T) {
	source, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(source)
	cmdIdx := strings.Index(src, "var modelsExerciseCmd = &cobra.Command")
	if cmdIdx < 0 {
		t.Fatal("models.go missing modelsExerciseCmd")
	}
	cmdSource := src[cmdIdx:]
	quiesceIdx := strings.Index(cmdSource, "confirmBenchmarkQuiescedEnvironment")
	loadIdx := strings.Index(cmdSource, "cfg, err := cmdutil.LoadConfig()")
	if quiesceIdx < 0 {
		t.Fatal("models exercise missing resource-contention confirmation")
	}
	if loadIdx < 0 {
		t.Fatal("models exercise missing config load")
	}
	if quiesceIdx > loadIdx {
		t.Fatalf("resource-contention confirmation starts after config load: confirm=%d load=%d", quiesceIdx, loadIdx)
	}
}

func TestConfirmBenchmarkQuiescedEnvironment_AssumeQuiesced(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)

	if err := confirmBenchmarkQuiescedEnvironment(cmd, true); err != nil {
		t.Fatalf("confirmBenchmarkQuiescedEnvironment: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "Resource contention warning") {
		t.Fatalf("missing contention warning: %q", got)
	}
	if !strings.Contains(got, "▌ Resource contention warning") {
		t.Fatalf("missing benchmark section title styling: %q", got)
	}
	if !strings.Contains(got, "Local models") || !strings.Contains(got, "materially lower measured quality") {
		t.Fatalf("missing local model contention warning: %q", got)
	}
	if !strings.Contains(got, "continuing without interactive confirmation") {
		t.Fatalf("missing assume-quiesced continuation: %q", got)
	}
}

func TestModelsListSuppressesLogsBeforeConfigLoad(t *testing.T) {
	source, err := os.ReadFile("models.go")
	if err != nil {
		t.Fatalf("read models.go: %v", err)
	}
	src := string(source)
	cmdIdx := strings.Index(src, "var modelsListCmd = &cobra.Command")
	if cmdIdx < 0 {
		t.Fatal("models.go missing modelsListCmd")
	}
	cmdSource := src[cmdIdx:]
	suppressIdx := strings.Index(cmdSource, "restoreLogLevel := suppressBenchmarkFrameworkLogs()")
	loadIdx := strings.Index(cmdSource, "cfg, err := cmdutil.LoadConfig()")
	if suppressIdx < 0 {
		t.Fatal("models list missing scorecard log suppression")
	}
	if loadIdx < 0 {
		t.Fatal("models list missing config load")
	}
	if suppressIdx > loadIdx {
		t.Fatalf("models list log suppression starts after config load: suppress=%d load=%d", suppressIdx, loadIdx)
	}
}

func TestFormatExerciseFailureDetail_ProviderTimeoutShowsBudget(t *testing.T) {
	got := formatExerciseFailureDetail(llm.PromptOutcome{
		OutcomeClass:    llm.ExerciseOutcomeProviderTimeout,
		PromptTimeoutMs: int64((90 * time.Second) / time.Millisecond),
		Err:             errors.New("API error: internal error"),
	})
	if !strings.Contains(got, "1m30s") {
		t.Fatalf("timeout detail = %q, want timeout budget", got)
	}
	if strings.Contains(got, "internal error") {
		t.Fatalf("timeout detail leaked raw provider text: %q", got)
	}
}

func TestFormatExerciseModelPlanLineShowsBaseTimeout(t *testing.T) {
	cfg := testModelsConfig("ollama/phi4-reasoning:14b", nil)
	cfg.Providers["ollama"] = core.ProviderConfig{IsLocal: true}
	line := formatExerciseModelPlanLine(&cfg, exerciseModelPlan{
		Model:         "ollama/phi4-reasoning:14b",
		PromptFilters: []string{"EXECUTION:C0", "MEMORY_RECALL:C0"},
	})
	if !strings.Contains(line, "local") {
		t.Fatalf("plan line = %q, want local provider label", line)
	}
	if !strings.Contains(line, "     2") {
		t.Fatalf("plan line = %q, want row count", line)
	}
	if !strings.Contains(line, "5m0s") {
		t.Fatalf("plan line = %q, want resolved local base timeout", line)
	}
}

func TestFormatExerciseModelPlanHeader(t *testing.T) {
	header := formatExerciseModelPlanHeader()
	for _, want := range []string{"MODEL", "ROUTE", "ROWS", "BASE TIMEOUT"} {
		if !strings.Contains(header, want) {
			t.Fatalf("plan header = %q, want %q", header, want)
		}
	}
	separator := formatExerciseModelPlanSeparator()
	if !strings.HasPrefix(separator, benchmarkFieldIndent+"──") {
		t.Fatalf("plan separator = %q, want indented rule", separator)
	}
	cfg := testModelsConfig("openrouter/openai/gpt-4o-mini", nil)
	cfg.Providers["openrouter"] = core.ProviderConfig{IsLocal: false}
	line := formatExerciseModelPlanLine(&cfg, exerciseModelPlan{
		Model:         "openrouter/openai/gpt-4o-mini",
		PromptFilters: []string{"EXECUTION:C0"},
	})
	if strings.Index(header, "ROUTE") != strings.Index(line, "cloud") {
		t.Fatalf("route column not aligned:\n%q\n%q", header, line)
	}
	if !strings.Contains(line, "     1  2m0s") {
		t.Fatalf("row-count/base-timeout columns not rendered:\n%q", line)
	}
}

func TestFormatExerciseTimeoutScaleExplainsWarmupAndComplexity(t *testing.T) {
	got := formatExerciseTimeoutScale()
	for _, want := range []string{"C0/C1 base", "C2 1.5", "C3 2", "C4 2.5", "cold warm-up 2", "warm-transition base"} {
		if !strings.Contains(got, want) {
			t.Fatalf("timeout scale = %q, want %q", got, want)
		}
	}
}

func TestFormatOutcomeClassUsesConciseOperatorLabels(t *testing.T) {
	cases := map[llm.ExerciseOutcomeClass]string{
		llm.ExerciseOutcomeProviderTimeout:       "llm timeout",
		llm.ExerciseOutcomeQualityGateFailure:    "quality fail",
		llm.ExerciseOutcomeInvalidRequest:        "bad request",
		llm.ExerciseOutcomeAuthenticationFailure: "auth fail",
		llm.ExerciseOutcomeCircuitOpen:           "circuit open",
	}
	for class, want := range cases {
		if got := formatOutcomeClass(class); got != want {
			t.Fatalf("formatOutcomeClass(%q) = %q, want %q", class, got, want)
		}
	}
}

func TestFormatExerciseFailureDetail_CreditExhaustionPreservesProviderDetail(t *testing.T) {
	got := formatExerciseFailureDetail(llm.PromptOutcome{
		OutcomeClass: llm.ExerciseOutcomeCreditExhausted,
		Err:          errors.New(`API error: provider moonshot returned 500: {"error":{"message":"insufficient balance"}}`),
	})
	if !strings.Contains(got, "insufficient balance") {
		t.Fatalf("credit exhaustion detail = %q, want provider quota detail", got)
	}
	if strings.Contains(got, "internal error") {
		t.Fatalf("credit exhaustion detail should not collapse to internal error: %q", got)
	}
}

func TestFormatExerciseFailureDetail_ProviderSelectionExplainsEligibility(t *testing.T) {
	got := formatExerciseFailureDetail(llm.PromptOutcome{
		OutcomeClass: llm.ExerciseOutcomeProviderSelection,
		Err:          errors.New("llm error: inference failed: llm error: thinking failed: llm error: no providers available"),
	})
	if !strings.Contains(got, "no eligible measured target") {
		t.Fatalf("provider selection detail = %q, want eligibility explanation", got)
	}
	if strings.Contains(got, "llm error") || strings.Contains(got, "transport") {
		t.Fatalf("provider selection detail leaked misleading raw text: %q", got)
	}
}

func TestFormatExerciseFailureDetail_InvalidRequestShowsProviderRejection(t *testing.T) {
	got := formatExerciseFailureDetail(llm.PromptOutcome{
		OutcomeClass: llm.ExerciseOutcomeInvalidRequest,
		Err:          errors.New(`llm error: inference failed: llm error: thinking failed: llm error: all providers failed: llm error: provider ollama returned 400: {"error":{"message":"invalid template: tools are not supported by this model","type":"invalid_request_error"}}`),
	})
	if !strings.Contains(got, "provider ollama returned 400") {
		t.Fatalf("invalid request detail = %q, want provider status", got)
	}
	if !strings.Contains(got, "invalid template") {
		t.Fatalf("invalid request detail = %q, want provider body", got)
	}
	if strings.Contains(got, "all providers failed") || strings.Contains(got, "thinking failed") {
		t.Fatalf("invalid request detail leaked wrapper chain: %q", got)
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

func TestExerciseRunLifecycleHelpers(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exercise.db"))
	if err != nil {
		t.Fatalf("open exercise db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := testModelsConfig("ollama/gemma4", nil)

	runID, err := startExerciseRun(context.Background(), store, cfg, []string{"ollama/gemma4"}, 1, exerciseConfigMap(cfg), "TOOL_USE", "TOOL_USE:C2", "skip")
	if err != nil {
		t.Fatalf("startExerciseRun: %v", err)
	}
	if runID == "" {
		t.Fatal("runID should be generated")
	}
	err = appendExerciseRunResult(context.Background(), store, runID, llm.PromptOutcome{
		Model: "ollama/gemma4",
		Prompt: llm.ExercisePrompt{
			Prompt:     "Say hello.",
			Intent:     llm.IntentConversation,
			Complexity: llm.ComplexitySimple,
		},
		Content:      "hello",
		Quality:      0.9,
		LatencyMs:    1234,
		Passed:       true,
		OutcomeClass: llm.ExerciseOutcomeCleanPass,
	})
	if err != nil {
		t.Fatalf("appendExerciseRunResult: %v", err)
	}
	err = completeExerciseRun(context.Background(), store, cfg, runID, "completed", "", []string{"ollama/gemma4"})
	if err != nil {
		t.Fatalf("completeExerciseRun: %v", err)
	}
	runs := db.ListBaselineRuns(context.Background(), store, 1)
	if len(runs) != 1 {
		t.Fatalf("baseline runs = %d, want 1", len(runs))
	}
	if runs[0].Initiator != "cli" {
		t.Fatalf("initiator = %q, want cli", runs[0].Initiator)
	}
	if runs[0].Notes != "intent filter: TOOL_USE prompt filter: TOOL_USE:C2 warmup: skip" {
		t.Fatalf("notes = %q, want combined filter/warmup note", runs[0].Notes)
	}
	entries := db.ExerciseScorecard(context.Background(), store)
	if len(entries) != 1 || entries[0].Model != "ollama/gemma4" {
		t.Fatalf("scorecard entries = %#v, want persisted ollama/gemma4 result", entries)
	}
}

func TestStartExerciseRun_OmitsNotesWithoutIntentFilter(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exercise.db"))
	if err != nil {
		t.Fatalf("open exercise db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := testModelsConfig("ollama/gemma4", nil)

	if _, err := startExerciseRun(context.Background(), store, cfg, []string{"ollama/gemma4"}, 1, exerciseConfigMap(cfg), "", "", ""); err != nil {
		t.Fatalf("startExerciseRun: %v", err)
	}
	runs := db.ListBaselineRuns(context.Background(), store, 1)
	if len(runs) != 1 {
		t.Fatalf("baseline runs = %d, want 1", len(runs))
	}
	if runs[0].Notes != "" {
		t.Fatalf("notes = %q, want empty", runs[0].Notes)
	}
}

func TestCurrentGitRevision_TrimsOutput(t *testing.T) {
	rev := currentGitRevision()
	if strings.Contains(rev, "\n") {
		t.Fatalf("git revision contains newline: %q", rev)
	}
}

func TestFormatExercisePreviewSingleLineSafe(t *testing.T) {
	raw := "\x1b[31m**C**\x1b[0m\n\n```c\nvoid reverse(char *s) {\n\tif (!s) return;\r\n}\n```"

	preview := formatExercisePreview(raw, 80)

	for _, forbidden := range []string{"\n", "\r", "\t", "\x1b", "```"} {
		if strings.Contains(preview, forbidden) {
			t.Fatalf("preview contains forbidden sequence %q: %q", forbidden, preview)
		}
	}
	if !strings.Contains(preview, "void reverse") {
		t.Fatalf("preview lost useful content: %q", preview)
	}
	if len([]rune(preview)) > 83 {
		t.Fatalf("preview was not bounded: %d runes in %q", len([]rune(preview)), preview)
	}
}

func TestFormatExercisePreviewRendersChatRoleTokenAsLabel(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	preview := formatExercisePreview("<|assistant|>Hey there!", 80)
	if preview != "assistant: Hey there!" {
		t.Fatalf("preview = %q, want role label", preview)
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
