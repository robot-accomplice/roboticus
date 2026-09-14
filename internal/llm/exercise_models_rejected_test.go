package llm

import (
	"context"
	"testing"
	"time"
)

// A framework-authored response is never quality-graded: it is not the model's work, and scoring it
// measures the framework's prose.
//
// The dispatch states that as a FLAG. It used to arrive as prose alone, recognised by matching two
// English phrases, and that is no longer a state the live path can produce: every framework-authored
// answer now carries Outcome.ResponseRejected -- the guard-exhaustion path, the loop's
// honest-limitation fallbacks, and the autonomous denial alike. The matcher survives for one job
// only, classifying PERSISTED rows written before the class was recorded
// (NormalizeExerciseResultClass); TestExerciseContentIsFrameworkWithheld below still covers it there.
// Asserting the live path through prose would pin a reconstruction of a fact the framework states.
func TestExerciseModels_FrameworkWithheldResponseIsNotQualityGraded(t *testing.T) {
	withheld := "We held this back rather than send it — it repeatedly failed a required accuracy or safety check, so we won't present it as a finished answer. Nothing was fabricated. Try the request again, or rephrase what you need."
	prompts := []ExercisePrompt{
		{Prompt: "What is 2 + 2?", Intent: IntentToolUse, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
			Mode:                  ScoringModeDirectFact,
			Concision:             ConcisionPrefer,
			ToolExpectation:       ToolExpectationContraindicated,
			SemanticHints:         []string{"4", "four"},
			SemanticHintThreshold: 1,
		}},
	}
	original := ExerciseMatrix
	ExerciseMatrix = prompts
	defer func() { ExerciseMatrix = original }()

	var seen PromptOutcome
	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:     []string{"test-model"},
		Iterations: 1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			return PromptDispatch{ResponseText: withheld, LatencyMs: 1, ResponseRejected: true}, nil
		},
		SendWarmup:   func(context.Context, string, time.Duration) WarmupResult { return WarmupResult{LatencyMs: 1} },
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
		OnPrompt:     func(o PromptOutcome) { seen = o },
	})
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}

	got := report.Models[0]
	if seen.OutcomeClass != ExerciseOutcomeResponseRejected {
		t.Fatalf("outcome class = %q, want %q", seen.OutcomeClass, ExerciseOutcomeResponseRejected)
	}
	if seen.Quality != 0 {
		t.Fatalf("quality = %.2f, want 0 for withheld framework response", seen.Quality)
	}
	if seen.Passed {
		t.Fatalf("withheld framework response must not pass")
	}
	if got.AvgQuality != 0 {
		t.Fatalf("avg quality = %.2f, want 0 (no misleading partial credit)", got.AvgQuality)
	}
	if len(got.IntentQuality) != 0 {
		t.Fatalf("withheld response must not count as efficacy evidence: %#v", got.IntentQuality)
	}
}

func TestExerciseModels_PipelineRejectedFlagIsNotQualityGraded(t *testing.T) {
	prompts := []ExercisePrompt{
		{Prompt: "Say hello.", Intent: IntentConversation, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
			Mode:                  ScoringModeConversational,
			Concision:             ConcisionPrefer,
			ToolExpectation:       ToolExpectationContraindicated,
			SemanticHints:         []string{"hello"},
			SemanticHintThreshold: 1,
		}},
	}
	original := ExerciseMatrix
	ExerciseMatrix = prompts
	defer func() { ExerciseMatrix = original }()

	blocker := "We couldn't carry that out from here — this turn only had read-only introspection tools available."
	var seen PromptOutcome
	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:     []string{"test-model"},
		Iterations: 1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			return PromptDispatch{
				ResponseText:     blocker,
				LatencyMs:        1,
				ResponseRejected: true,
			}, nil
		},
		SendWarmup:   func(context.Context, string, time.Duration) WarmupResult { return WarmupResult{LatencyMs: 1} },
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
		OnPrompt:     func(o PromptOutcome) { seen = o },
	})
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}

	if seen.OutcomeClass != ExerciseOutcomeResponseRejected {
		t.Fatalf("outcome class = %q, want %q", seen.OutcomeClass, ExerciseOutcomeResponseRejected)
	}
	if report.Models[0].AvgQuality != 0 {
		t.Fatalf("avg quality = %.2f, want 0", report.Models[0].AvgQuality)
	}
}

func TestExerciseContentIsFrameworkWithheld(t *testing.T) {
	withheld := "We held this back rather than send it — it repeatedly failed a required accuracy or safety check."
	if !ExerciseContentIsFrameworkWithheld(withheld) {
		t.Fatal("expected legacy withheld template to be detected")
	}
	if ExerciseContentIsFrameworkWithheld("The answer is 4.") {
		t.Fatal("ordinary model answer must not be classified as withheld")
	}
}
