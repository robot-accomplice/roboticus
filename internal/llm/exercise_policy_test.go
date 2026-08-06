package llm

import (
	"testing"
	"time"
)

func TestExercisePromptTimeout_ScalesByComplexity(t *testing.T) {
	base := 120 * time.Second

	tests := []struct {
		name   string
		prompt ExercisePrompt
		want   time.Duration
	}{
		{
			name:   "trivial rows keep the resolved per-model timeout",
			prompt: ExercisePrompt{Intent: IntentExecution, Complexity: ComplexityTrivial},
			want:   120 * time.Second,
		},
		{
			name:   "simple rows keep base timeout",
			prompt: ExercisePrompt{Intent: IntentExecution, Complexity: ComplexitySimple},
			want:   120 * time.Second,
		},
		{
			name:   "moderate rows get 1.5x budget",
			prompt: ExercisePrompt{Intent: IntentExecution, Complexity: ComplexityModerate},
			want:   180 * time.Second,
		},
		{
			name:   "complex rows get 2x budget",
			prompt: ExercisePrompt{Intent: IntentDelegation, Complexity: ComplexityComplex},
			want:   240 * time.Second,
		},
		{
			name:   "expert rows get 2.5x budget",
			prompt: ExercisePrompt{Intent: IntentCoding, Complexity: ComplexityExpert},
			want:   300 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExercisePromptTimeout(base, tt.prompt)
			if got != tt.want {
				t.Fatalf("ExercisePromptTimeout(%s) = %v, want %v", tt.prompt.Complexity.String(), got, tt.want)
			}
		})
	}
}

func TestExerciseTurnTimeout_IsSeparateFromModelCallTimeout(t *testing.T) {
	modelCallTimeout := 120 * time.Second

	got := ExerciseTurnTimeout(modelCallTimeout)
	want := 360 * time.Second
	if got != want {
		t.Fatalf("ExerciseTurnTimeout() = %v, want %v", got, want)
	}
}

func TestExerciseTurnTimeout_HasFiniteBaselineCap(t *testing.T) {
	got := ExerciseTurnTimeout(10 * time.Minute)
	want := 15 * time.Minute
	if got != want {
		t.Fatalf("ExerciseTurnTimeout() = %v, want cap %v", got, want)
	}
}

func TestTurnBudgetForCallTimeout_ScalesCapsAndZero(t *testing.T) {
	if got := TurnBudgetForCallTimeout(300 * time.Second); got != 900*time.Second {
		t.Fatalf("TurnBudgetForCallTimeout(300s) = %v, want 900s (3x)", got)
	}
	if got := TurnBudgetForCallTimeout(10 * time.Minute); got != 15*time.Minute {
		t.Fatalf("TurnBudgetForCallTimeout(10m) = %v, want 15m cap", got)
	}
	if got := TurnBudgetForCallTimeout(0); got != 0 {
		t.Fatalf("TurnBudgetForCallTimeout(0) = %v, want 0 (no budget floor)", got)
	}
}

func TestService_ModelCallTimeout_ResolvesPerProviderDefault(t *testing.T) {
	local, err := NewClient(&Provider{Name: "ollama", IsLocal: true})
	if err != nil {
		t.Fatalf("NewClient(local): %v", err)
	}
	cloud, err := NewClient(&Provider{Name: "openai"})
	if err != nil {
		t.Fatalf("NewClient(cloud): %v", err)
	}
	svc := &Service{providers: map[string]*Client{"ollama": local, "openai": cloud}}

	// 600s, the margin-corrected local default (see defaultLocalCallTimeout): a local model's
	// completing turns were measured at 174-240s and a 300s cap killed the ones that crept past it.
	if got := svc.ModelCallTimeout("ollama/qwen3:14b"); got != 600*time.Second {
		t.Fatalf("local model call timeout = %v, want 600s", got)
	}
	if got := svc.ModelCallTimeout("openai/gpt-5"); got != 120*time.Second {
		t.Fatalf("cloud model call timeout = %v, want 120s", got)
	}
	if got := svc.ModelCallTimeout("unknown/model"); got != 0 {
		t.Fatalf("unknown provider call timeout = %v, want 0 (caller default)", got)
	}
}
