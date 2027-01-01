package models

// Code organization: test file split by responsibility (~500-line cap).

import (
	"context"
	"fmt"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"path/filepath"
	"testing"
)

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
