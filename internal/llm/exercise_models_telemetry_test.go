// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/modelstate"
)

func TestExerciseModels_CapturesModelStateSnapshots(t *testing.T) {
	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		return PromptDispatch{ResponseText: "ok", LatencyMs: 1}, nil
	}
	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		return WarmupResult{LatencyMs: 1}
	}

	var seen PromptOutcome
	req := ExerciseRequest{
		Models:       []string{"ollama/test-model"},
		IntentFilter: func() *IntentClass { v := IntentToolUse; return &v }(),
		Iterations:   1,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		OnPrompt: func(o PromptOutcome) {
			seen = o
		},
		SampleModelState: func(ctx context.Context, model string) *modelstate.Snapshot {
			state := modelstate.Snapshot{
				CollectedAt:        "2026-04-21T12:00:00Z",
				Model:              model,
				Provider:           "ollama",
				ProviderConfigured: true,
				ProviderReachable:  true,
				ModelAvailable:     true,
				ModelLoaded:        true,
				StateClass:         "ready",
			}
			return &state
		},
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	if _, err := ExerciseModels(context.Background(), req); err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if seen.ModelStateStart == nil || seen.ModelStateEnd == nil {
		t.Fatalf("expected prompt outcomes to carry model-state snapshots: %+v", seen)
	}
	if seen.ModelStateEnd.StateClass != "ready" {
		t.Fatalf("end state = %q, want ready", seen.ModelStateEnd.StateClass)
	}
}

func TestExerciseModels_UsesModelAttributableLatencyForScorecards(t *testing.T) {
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

	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		return PromptDispatch{
			ResponseText: "4",
			LatencyMs:    1_000,
			PhaseTimings: &ExercisePhaseTimings{
				TotalMs:             1_000,
				ModelInferenceMs:    250,
				ToolExecutionMs:     100,
				FrameworkOverheadMs: 650,
			},
		}, nil
	}
	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		return WarmupResult{LatencyMs: 1}
	}

	intent := IntentToolUse
	var seen PromptOutcome
	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:       []string{"m"},
		IntentFilter: &intent,
		Iterations:   1,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		OnPrompt: func(o PromptOutcome) {
			seen = o
		},
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
	})
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	got := report.Models[0]
	latencies := got.Latencies[intent.String()]
	if len(latencies) != 1 {
		t.Fatalf("model-attributable latency count = %d, want 1: %v", len(latencies), latencies)
	}
	for _, latency := range latencies {
		if latency != 250 {
			t.Fatalf("model-attributable latency = %v, want every observation to be 250", latencies)
		}
	}
	if seen.LatencyMs != 1_000 {
		t.Fatalf("prompt outcome turn latency = %d, want 1000", seen.LatencyMs)
	}
	if seen.ModelLatencyMs != 250 {
		t.Fatalf("prompt outcome model latency = %d, want 250", seen.ModelLatencyMs)
	}
	if seen.OutcomeClass != ExerciseOutcomeCleanPass {
		t.Fatalf("prompt outcome class = %q, want clean_pass", seen.OutcomeClass)
	}
	phase := got.PhaseLatencies["TOTAL_PIPELINE"]
	if len(phase) != 1 {
		t.Fatalf("phase total latency count = %d, want 1: %v", len(phase), phase)
	}
	for _, latency := range phase {
		if latency != 1_000 {
			t.Fatalf("phase total latency = %v, want every observation to be 1000", phase)
		}
	}
}

func TestExerciseModels_ClassifiesTimeoutAndSlowPass(t *testing.T) {
	prompts := []ExercisePrompt{
		{Prompt: "Say hello.", Intent: IntentConversation, Complexity: ComplexitySimple, ScoringContract: ExerciseScoringContract{
			Mode:                  ScoringModeConversational,
			Concision:             ConcisionPrefer,
			ToolExpectation:       ToolExpectationContraindicated,
			SemanticHints:         []string{"hello"},
			SemanticHintThreshold: 1,
		}},
		{Prompt: "What is 2 + 2?", Intent: IntentToolUse, Complexity: ComplexitySimple, ScoringContract: ExerciseScoringContract{
			Mode:                  ScoringModeDirectFact,
			Concision:             ConcisionPrefer,
			ToolExpectation:       ToolExpectationContraindicated,
			SemanticHints:         []string{"4"},
			SemanticHintThreshold: 1,
		}},
	}
	original := ExerciseMatrix
	ExerciseMatrix = prompts
	defer func() { ExerciseMatrix = original }()

	var classes []ExerciseOutcomeClass
	call := 0
	_, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:     []string{"m"},
		Iterations: 1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			call++
			if call == 1 {
				return PromptDispatch{ResponseText: "hello", LatencyMs: 900}, nil
			}
			return PromptDispatch{LatencyMs: 1000}, context.DeadlineExceeded
		},
		SendWarmup:   func(context.Context, string, time.Duration) WarmupResult { return WarmupResult{LatencyMs: 1} },
		OnPrompt:     func(o PromptOutcome) { classes = append(classes, o.OutcomeClass) },
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
	})
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if len(classes) != 2 {
		t.Fatalf("classes = %v, want 2 observations", classes)
	}
	if classes[0] != ExerciseOutcomeSlowPass {
		t.Fatalf("first class = %q, want slow_pass", classes[0])
	}
	if classes[1] != ExerciseOutcomeProviderTimeout {
		t.Fatalf("second class = %q, want provider_timeout", classes[1])
	}
}

// TestExerciseModels_ContextCancellation confirms ctx cancel propagates
// through the orchestrator and returns whatever partial data accrued.
// Callers can use this for Ctrl-C behavior during long baseline runs.
func TestExerciseModels_ContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	callCount := 0
	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		callCount++
		if callCount == 2 {
			cancel()
		}
		return PromptDispatch{ResponseText: "ok", LatencyMs: 1}, nil
	}
	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		return WarmupResult{LatencyMs: 1}
	}

	req := ExerciseRequest{
		Models:       []string{"m"},
		Iterations:   1,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	report, err := ExerciseModels(ctx, req)
	if err != context.Canceled {
		t.Fatalf("err = %v; want context.Canceled", err)
	}
	// Partial progress: at least one prompt should have landed on the report.
	if len(report.Models) != 1 {
		t.Fatalf("want 1 model in partial report; got %d", len(report.Models))
	}
	if report.Models[0].Pass < 1 {
		t.Fatalf("want at least 1 passed prompt in partial report; got %d", report.Models[0].Pass)
	}
}
