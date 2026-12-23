package llm

import (
	"context"
	"testing"
	"time"
)

func TestExerciseRowPassed_RequiresFullCorrectnessOnExecutionCodingRows(t *testing.T) {
	t.Run("partial correctness 0.585 with quality 0.57 fails pass gate", func(t *testing.T) {
		ev := &CodingArtifactEvidence{
			Evaluator:           "execution_grounded:expr_eval",
			Compiled:            true,
			CorrectnessTotal:    200,
			CorrectnessFraction: 0.585,
		}
		if ExerciseRowPassed(0.57, ev) {
			t.Fatal("expected ExerciseRowPassed=false when CorrectnessFraction=0.585")
		}
	})

	t.Run("full correctness 1.0 with gofmt warning (quality 0.90) passes", func(t *testing.T) {
		ev := &CodingArtifactEvidence{
			Evaluator:           "execution_grounded:expr_eval",
			Compiled:            true,
			CorrectnessTotal:    200,
			CorrectnessFraction: 1.0,
			GofmtClean:          false,
		}
		if !ExerciseRowPassed(0.90, ev) {
			t.Fatal("expected ExerciseRowPassed=true when CorrectnessFraction=1.0 and quality=0.90")
		}
	})
}

func TestExerciseModels_CodingPartialCorrectnessIsQualityGateFailure(t *testing.T) {
	// A buggy Balanced implementation that returns "true" for everything compiles
	// and gets ~50% correctness (partial quality >= 0.50), but MUST NOT pass (#321).
	buggyBalanced := "```go\npackage main\n\nfunc Balanced(s string) string {\n\treturn \"true\"\n}\n```"
	// A correct but unformatted Balanced implementation gets 100% correctness
	// with a gofmt deduction (quality ~0.90) and MUST pass (#321).
	unformattedCorrect := "```go\npackage main\nfunc Balanced(s string) string {\nstack := []rune{}\nfor _, r := range s {\nswitch r {\ncase '(', '[', '{': stack = append(stack, r)\ncase ')', ']', '}':\nif len(stack)==0 { return \"false\" }\ntop := stack[len(stack)-1]\nstack = stack[:len(stack)-1]\nif (r==')'&&top!='(')||(r==']'&&top!='[')||(r=='}'&&top!='{') { return \"false\" }\n}\n}\nif len(stack)==0 { return \"true\" }\nreturn \"false\"\n}\n```"

	prompt := ResolveExercisePrompt(
		"Write a Go function `func Balanced(s string) string` that returns \"true\" if every (), [], and {} in s is correctly matched and nested, otherwise \"false\". Ignore all other characters. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.",
		IntentCoding,
		ComplexityModerate,
	)

	orig := ExerciseMatrix
	ExerciseMatrix = []ExercisePrompt{prompt}
	defer func() { ExerciseMatrix = orig }()

	runOne := func(reply string) PromptOutcome {
		var got PromptOutcome
		_, err := ExerciseModels(context.Background(), ExerciseRequest{
			Models:     []string{"test-model"},
			Iterations: 1,
			WarmupMode: ExerciseWarmupSkip,
			SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
				return PromptDispatch{ResponseText: reply, LatencyMs: 10}, nil
			},
			SendWarmup: func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
				return WarmupResult{}
			},
			IsLocal:      func(model string) bool { return false },
			ModelTimeout: func(model string) time.Duration { return 30 * time.Second },
			OnPrompt:     func(o PromptOutcome) { got = o },
		})
		if err != nil {
			t.Fatalf("ExerciseModels: %v", err)
		}
		return got
	}

	buggy := runOne(buggyBalanced)
	if buggy.ArtifactEvidence == nil || buggy.ArtifactEvidence.ToolchainMissing {
		t.Skip("go toolchain unavailable")
	}
	if buggy.Passed {
		t.Fatalf("buggy coding row must not pass: quality=%.3f correctness=%.3f class=%s",
			buggy.Quality, buggy.ArtifactEvidence.CorrectnessFraction, buggy.OutcomeClass)
	}
	if buggy.OutcomeClass != ExerciseOutcomeQualityGateFailure {
		t.Errorf("buggy coding class = %q, want %q", buggy.OutcomeClass, ExerciseOutcomeQualityGateFailure)
	}
	if buggy.Quality <= 0.20 {
		t.Errorf("buggy coding quality = %.3f, expected partial quality score preserved", buggy.Quality)
	}

	okRow := runOne(unformattedCorrect)
	if !okRow.Passed {
		t.Fatalf("100%%-correct unformatted coding row must pass: quality=%.3f correctness=%.3f class=%s",
			okRow.Quality, okRow.ArtifactEvidence.CorrectnessFraction, okRow.OutcomeClass)
	}
	if okRow.OutcomeClass != ExerciseOutcomeCleanPass {
		t.Errorf("correct coding class = %q, want %q", okRow.OutcomeClass, ExerciseOutcomeCleanPass)
	}
}
