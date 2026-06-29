package models

// Code organization: test file split by responsibility (~500-line cap).

import (
	"bytes"
	"context"
	"path/filepath"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"strings"
	"testing"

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

func TestModelsListCmd_HidesInactiveScorecardRowsByDefault(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "scorecard-filter.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open temp scorecard db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := db.InsertBaselineRun(context.Background(), store, db.BaselineRunRow{
		RunID:      "run-filter",
		Initiator:  "test",
		Status:     "completed",
		ModelCount: 2,
		Models:     []string{"openrouter/openai/gpt-4o-mini", "anthropic/claude-opus-4.1"},
		Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	for _, fixture := range []struct {
		id, model, intent string
		quality           float64
	}{
		{"row-active", "openrouter/openai/gpt-4o-mini", "TOOL_USE", 0.84},
		{"row-inactive", "anthropic/claude-opus-4.1", "CODING", 0.91},
	} {
		if err := db.InsertExerciseResult(context.Background(), store, db.ExerciseResultRow{
			ID:          fixture.id,
			RunID:       "run-filter",
			Model:       fixture.model,
			IntentClass: fixture.intent,
			Complexity:  "trivial",
			Prompt:      "2+2",
			Content:     "4",
			Quality:     fixture.quality,
			LatencyMs:   1200,
			Passed:      true,
			ResultClass: string(llm.ExerciseOutcomeCleanPass),
		}); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", fixture.id, err)
		}
	}
	withModelsListConfig(t, dbPath)
	_ = modelsListCmd.Flags().Set("include-inactive", "false")

	out := captureStdout(t, func() {
		if err := modelsListCmd.RunE(modelsListCmd, nil); err != nil {
			t.Fatalf("models list default filter: %v", err)
		}
	})
	if !strings.Contains(out, "openrouter/openai/gpt-4o-mini") {
		t.Fatalf("active routed model missing from default list:\n%s", out)
	}
	if strings.Contains(out, "anthropic/claude-opus-4.1") {
		t.Fatalf("inactive historical model should be hidden by default:\n%s", out)
	}
	if strings.Contains(out, "ROUTE") {
		t.Fatalf("ROUTE column should only appear with --include-inactive:\n%s", out)
	}

	if err := modelsListCmd.Flags().Set("include-inactive", "true"); err != nil {
		t.Fatalf("set include-inactive: %v", err)
	}
	t.Cleanup(func() { _ = modelsListCmd.Flags().Set("include-inactive", "false") })

	out = captureStdout(t, func() {
		if err := modelsListCmd.RunE(modelsListCmd, nil); err != nil {
			t.Fatalf("models list include-inactive: %v", err)
		}
	})
	if !strings.Contains(out, "anthropic/claude-opus-4.1") {
		t.Fatalf("inactive model missing with --include-inactive:\n%s", out)
	}
	if !strings.Contains(out, "ROUTE") {
		t.Fatalf("ROUTE column missing with --include-inactive:\n%s", out)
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
