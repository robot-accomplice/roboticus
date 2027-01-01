package llm

import (
	"testing"
	"time"

	"roboticus/internal/core"
)

// A hard guard block returns core.ErrPolicy (wrapped by pipeline as core.ErrLLM).
// Models exercise must classify it as ExerciseOutcomeQualityGateFailure, never as
// model_unavailable or transport_error (which would abort the benchmark run).
func TestClassifyExerciseFailure_GuardBlockIsQualityGateFailure(t *testing.T) {
	guardErr := core.WrapError(
		core.ErrLLM,
		"inference failed",
		core.NewError(core.ErrPolicy, "false permanent capability or authority denial"),
	)
	got := classifyExerciseFailure(guardErr, 1200, 60*time.Second, nil, nil)
	if got != ExerciseOutcomeQualityGateFailure {
		t.Fatalf("classifyExerciseFailure(guard block) = %q, want %q", got, ExerciseOutcomeQualityGateFailure)
	}
}
