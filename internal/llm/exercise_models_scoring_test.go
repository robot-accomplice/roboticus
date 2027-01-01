// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/modelstate"
)

func TestExerciseModels_EmptyResponsesCountAsZeroQualityEvidence(t *testing.T) {
	prompts := []ExercisePrompt{
		{Prompt: "What is 2 + 2?", Intent: IntentToolUse, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
			Mode:                  ScoringModeDirectFact,
			Concision:             ConcisionPrefer,
			ToolExpectation:       ToolExpectationContraindicated,
			SemanticHints:         []string{"4", "four"},
			SemanticHintThreshold: 1,
		}},
		{Prompt: "Say hello.", Intent: IntentDelegation, Complexity: ComplexityTrivial, ScoringContract: ExerciseScoringContract{
			Mode:                  ScoringModeConversational,
			Concision:             ConcisionPrefer,
			ToolExpectation:       ToolExpectationContraindicated,
			SemanticHints:         []string{"hello", "hi", "hey", "greetings"},
			SemanticHintThreshold: 1,
		}},
	}
	sendCount := 0
	req := ExerciseRequest{
		Models:       []string{"test-model"},
		IntentFilter: nil,
		Iterations:   1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			sendCount++
			if sendCount == 1 {
				return PromptDispatch{ResponseText: "4", LatencyMs: 1}, nil
			}
			return PromptDispatch{LatencyMs: 1}, nil
		},
		SendWarmup: func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
			return WarmupResult{LatencyMs: 1}
		},
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	original := ExerciseMatrix
	ExerciseMatrix = prompts
	defer func() { ExerciseMatrix = original }()

	report, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if len(report.Models) != 1 {
		t.Fatalf("models = %d; want 1", len(report.Models))
	}
	got := report.Models[0]
	wantFirst := ScoreExerciseResponse(prompts[0], "4")
	wantAvg := wantFirst / 2.0
	if got.AvgQuality != wantAvg {
		t.Fatalf("avg quality = %.4f; want %.4f", got.AvgQuality, wantAvg)
	}
	if got.IntentQuality[IntentToolUse.String()] != wantFirst {
		t.Fatalf("tool-use quality = %.4f; want %.4f", got.IntentQuality[IntentToolUse.String()], wantFirst)
	}
	if got.IntentQuality[IntentDelegation.String()] != 0 {
		t.Fatalf("delegation quality = %.4f; want 0 for empty-response intent", got.IntentQuality[IntentDelegation.String()])
	}
}

func TestExerciseModels_LowQualityRowsFailButRemainEfficacyEvidence(t *testing.T) {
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

	lowQualityResponse := "tool_call tool_call tool_call: this response intentionally avoids the requested answer and keeps expanding with irrelevant procedural language instead of returning the fact. It is verbose enough to violate the concise direct-fact contract and contains prohibited tool-call wording."
	var seen PromptOutcome
	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:     []string{"test-model"},
		Iterations: 1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			return PromptDispatch{ResponseText: lowQualityResponse, LatencyMs: 1}, nil
		},
		SendWarmup:   func(context.Context, string, time.Duration) WarmupResult { return WarmupResult{LatencyMs: 1} },
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
		OnPrompt: func(o PromptOutcome) {
			seen = o
		},
	})
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}

	got := report.Models[0]
	wantQuality := ScoreExerciseResponse(prompts[0], lowQualityResponse)
	if wantQuality >= DefaultExercisePassQualityFloor {
		t.Fatalf("test fixture scored %.2f; need below %.2f", wantQuality, DefaultExercisePassQualityFloor)
	}
	if got.Pass != 0 || got.Fail != 1 {
		t.Fatalf("pass/fail = %d/%d, want 0/1", got.Pass, got.Fail)
	}
	if seen.Passed {
		t.Fatalf("low-quality outcome was marked passed")
	}
	if seen.OutcomeClass != ExerciseOutcomeQualityGateFailure {
		t.Fatalf("outcome class = %q, want %q", seen.OutcomeClass, ExerciseOutcomeQualityGateFailure)
	}
	if got.AvgQuality != wantQuality {
		t.Fatalf("avg quality = %.4f; want preserved low-quality score %.4f", got.AvgQuality, wantQuality)
	}
	if got.IntentQuality[IntentToolUse.String()] != wantQuality {
		t.Fatalf("intent quality = %.4f; want %.4f", got.IntentQuality[IntentToolUse.String()], wantQuality)
	}
}

func TestExerciseModels_RequiredToolPromptFailsWithoutRecordedToolExecution(t *testing.T) {
	prompts := []ExercisePrompt{
		{Prompt: "Query the sessions database.", Intent: IntentToolUse, Complexity: ComplexityModerate, ScoringContract: ExerciseScoringContract{
			ToolExpectation: ToolExpectationRequired,
		}},
	}
	original := ExerciseMatrix
	ExerciseMatrix = prompts
	defer func() { ExerciseMatrix = original }()

	response := "I queried the database. There are 3 sessions created today."
	var seen PromptOutcome
	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:     []string{"test-model"},
		Iterations: 1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			return PromptDispatch{
				ResponseText: response,
				LatencyMs:    1,
				PhaseTimings: &ExercisePhaseTimings{ToolCallCount: 0},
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
	if seen.Passed {
		t.Fatalf("required-tool prompt passed without recorded tool execution")
	}
	if seen.Quality >= DefaultExercisePassQualityFloor {
		t.Fatalf("quality = %.2f; want below %.2f", seen.Quality, DefaultExercisePassQualityFloor)
	}
	if seen.OutcomeClass != ExerciseOutcomeQualityGateFailure {
		t.Fatalf("outcome class = %q, want %q", seen.OutcomeClass, ExerciseOutcomeQualityGateFailure)
	}
	if got := report.Models[0]; got.Pass != 0 || got.Fail != 1 {
		t.Fatalf("pass/fail = %d/%d, want 0/1", got.Pass, got.Fail)
	}
}

func TestExerciseModels_RequiredToolPromptCanPassWithRecordedToolExecution(t *testing.T) {
	prompts := []ExercisePrompt{
		{Prompt: "Query the sessions database.", Intent: IntentToolUse, Complexity: ComplexityModerate, ScoringContract: ExerciseScoringContract{
			ToolExpectation: ToolExpectationRequired,
		}},
	}
	original := ExerciseMatrix
	ExerciseMatrix = prompts
	defer func() { ExerciseMatrix = original }()

	response := "I queried the database. There are 3 sessions created today."
	var seen PromptOutcome
	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:     []string{"test-model"},
		Iterations: 1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			return PromptDispatch{
				ResponseText: response,
				LatencyMs:    1,
				PhaseTimings: &ExercisePhaseTimings{ToolCallCount: 1},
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
	if !seen.Passed {
		t.Fatalf("required-tool prompt with recorded execution failed at quality %.2f", seen.Quality)
	}
	if got := report.Models[0]; got.Pass != 1 || got.Fail != 0 {
		t.Fatalf("pass/fail = %d/%d, want 1/0", got.Pass, got.Fail)
	}
}

func TestExerciseModels_TransportErrorsAreValidityOnlyEvidence(t *testing.T) {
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

	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:     []string{"broken-model"},
		Iterations: 1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			return PromptDispatch{LatencyMs: 123}, errString("API error: internal error")
		},
		SendWarmup:   func(context.Context, string, time.Duration) WarmupResult { return WarmupResult{LatencyMs: 1} },
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
	})
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	got := report.Models[0]
	if got.Fail != 1 || got.Pass != 0 {
		t.Fatalf("pass/fail = %d/%d, want 0/1", got.Pass, got.Fail)
	}
	if len(got.IntentQuality) != 0 {
		t.Fatalf("transport failure should not create intent efficacy evidence: %#v", got.IntentQuality)
	}
	if len(got.Latencies[IntentConversation.String()]) != 0 {
		t.Fatalf("transport failure should not create model scorecard latency evidence: %#v", got.Latencies)
	}
}

func TestExerciseModels_ProviderBoundaryFailuresUseActionableOutcomeClasses(t *testing.T) {
	ready := &modelstate.Snapshot{
		ProviderConfigured: true,
		ProviderReachable:  true,
		ModelAvailable:     true,
		StateClass:         "ready",
	}
	unreachable := &modelstate.Snapshot{
		ProviderConfigured: true,
		ProviderReachable:  false,
		ModelAvailable:     false,
		StateClass:         "provider_unreachable",
	}
	missingModel := &modelstate.Snapshot{
		ProviderConfigured: true,
		ProviderReachable:  true,
		ModelAvailable:     false,
		StateClass:         "model_unavailable",
	}
	runnerFailed := &modelstate.Snapshot{
		ProviderConfigured: true,
		ProviderReachable:  true,
		ModelAvailable:     true,
		StateClass:         "runner_failure",
	}
	managedUnprobedCloud := &modelstate.Snapshot{
		Provider:           "deepseek",
		ProviderConfigured: true,
		ProviderReachable:  false,
		ModelAvailable:     false,
		StateClass:         "provider_managed",
	}

	cases := []struct {
		name          string
		err           error
		latencyMs     int64
		promptTimeout time.Duration
		start         *modelstate.Snapshot
		end           *modelstate.Snapshot
		want          ExerciseOutcomeClass
	}{
		{
			name:          "near budget provider timeout",
			err:           errString("API error: internal error"),
			latencyMs:     90_010,
			promptTimeout: 90 * time.Second,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeProviderTimeout,
		},
		{
			name:          "provider unreachable",
			err:           errString("Post http://localhost:11434/api/generate: connection refused"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         unreachable,
			end:           unreachable,
			want:          ExerciseOutcomeProviderUnreachable,
		},
		{
			name:          "model unavailable",
			err:           errString("model not found"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         missingModel,
			end:           missingModel,
			want:          ExerciseOutcomeModelUnavailable,
		},
		{
			name:          "invalid request",
			err:           errString("API error: bad request: context length exceeded"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeInvalidRequest,
		},
		{
			name:          "nested credit exhaustion",
			err:           core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrCreditExhausted, `provider moonshot returned 500: {"error":{"message":"insufficient balance"}}`)),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeCreditExhausted,
		},
		{
			name:          "masked quota body",
			err:           errString(`API error: provider moonshot returned 500: {"error":{"message":"no tokens left"}}`),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeCreditExhausted,
		},
		{
			name:          "provider server error",
			err:           errString("API error: internal error"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeProviderServerError,
		},
		{
			name:          "managed unprobed cloud provider does not imply unreachable",
			err:           errString(`provider deepseek returned 400: {"error":{"message":"The reasoning_content in the thinking mode must be passed back","type":"invalid_request_error"}}`),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         managedUnprobedCloud,
			end:           managedUnprobedCloud,
			want:          ExerciseOutcomeInvalidRequest,
		},
		{
			name:          "openrouter nested function schema rejection is provider contract failure",
			err:           errString(`provider openrouter returned 400: {"error":{"message":"Provider returned error","code":400,"metadata":{"raw":"{\"error\":{\"message\":\"Invalid schema for function 'cron': schema must have type 'object' and not have 'oneOf'/'anyOf'/'allOf'/'enum'/'not' at the top level.\",\"type\":\"invalid_request_error\",\"param\":\"tools[5].function.parameters\",\"code\":\"invalid_function_parameters\"}}"}}}`),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeInvalidRequest,
		},
		{
			name:          "ollama invalid template is provider contract failure",
			err:           errString(`provider ollama returned 400: {"error":{"message":"invalid template: tools are not supported by this model","type":"invalid_request_error"}}`),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeInvalidRequest,
		},
		{
			name:          "no providers available is pre-call provider selection failure",
			err:           errString("llm error: inference failed: llm error: thinking failed: llm error: no providers available"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeProviderSelection,
		},
		{
			name:          "circuit breaker exclusion is pre-call provider selection failure",
			err:           errString("llm error: all providers failed: llm error: provider ollama circuit breaker open"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeCircuitOpen,
		},
		{
			name:          "provider auth rejection is access failure",
			err:           core.NewError(core.ErrUnauthorized, "provider deepseek: Authentication Fails (governor)"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeAuthenticationFailure,
		},
		{
			name:          "runner failure",
			err:           errString("llama runner process exited"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           runnerFailed,
			want:          ExerciseOutcomeRunnerFailure,
		},
		{
			name:          "opaque transport error remains last resort",
			err:           errString("provider returned unusable completion"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeTransportError,
		},
		{
			// Grader defect #6: a 404 wrong-model-id says "or Permission denied",
			// which the auth branch used to swallow. Model-not-found must win.
			name:          "404 wrong model id is model-not-found, not auth",
			err:           errString(`provider moonshot returned 404: {"error":{"message":"Not found the model kimi-k3-code or Permission denied","type":"resource_not_found_error"}}`),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeModelNotFound,
		},
		{
			// A provider that RESPONDED but ignored the framework's forced
			// tool_choice=required is a framework-driving failure, not transport.
			name:          "ignored tool_choice=required is a framework-driving failure",
			err:           errString("reflection failed: provider openrouter ignored tool_choice=required (returned no tool calls)"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeForcedToolChoiceUnsupported,
		},
		{
			// The provider responded; the framework failed to parse its choices.
			// A parse defect is never transport_error.
			name:          "empty choices is a parse defect, not transport",
			err:           errString("thinking failed: empty choices in OpenAI response"),
			latencyMs:     120,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeParseEmptyChoices,
		},
		{
			// Loop exhaustion burns the whole budget, so the latency heuristic
			// used to mislabel it provider_timeout. Max-turns must win first.
			name:          "max turns exceeded is loop exhaustion, not a timeout",
			err:           errString("max turns exceeded (25)"),
			latencyMs:     299600,
			promptTimeout: 5 * time.Minute,
			start:         ready,
			end:           ready,
			want:          ExerciseOutcomeMaxTurnsExceeded,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyExerciseFailure(tc.err, tc.latencyMs, tc.promptTimeout, tc.start, tc.end)
			if got != tc.want {
				t.Fatalf("classifyExerciseFailure() = %q, want %q", got, tc.want)
			}
			if exerciseOutcomeCountsAsEfficacyEvidence(got) {
				t.Fatalf("%q should be validity/classification evidence, not efficacy evidence", got)
			}
		})
	}
}

// KOP-500: An empty model response from a healthy, serving model is a quality failure
// (not model_unavailable), and two consecutive empty-response rows must not abort the run.
func TestClassifyExerciseFailure_EmptyResponseIsQualityFailureAndDoesNotAbortRun(t *testing.T) {
	healthy := &modelstate.Snapshot{
		Provider:          "bundled-llama.cpp",
		Model:             "bundled-llama.cpp/nemotron.gguf",
		IsLocal:           true,
		ProviderReachable: true,
		ModelAvailable:    true,
		ModelLoaded:       true,
		StateClass:        "ready",
	}

	got := classifyExerciseFailure(errString("model returned an empty response"), 1200, 5*time.Minute, healthy, healthy)
	if got != ExerciseOutcomeQualityGateFailure {
		t.Fatalf("classifyExerciseFailure(empty response, healthy) = %q, want %q", got, ExerciseOutcomeQualityGateFailure)
	}
	if !exerciseOutcomeCountsAsEfficacyEvidence(got) {
		t.Fatalf("%q must count as model-quality evidence", got)
	}

	req := ExerciseRequest{Progress: &strings.Builder{}}
	mr := newModelExerciseResult("bundled-llama.cpp/nemotron.gguf")
	consecutiveUnreachable, consecutiveSlow := 0, 0
	unreachableProviders := map[string]struct{}{}
	for row := 1; row <= 2; row++ {
		if stop := checkLocalExerciseStop(req, true, "bundled-llama.cpp", got, &consecutiveUnreachable, &consecutiveSlow, unreachableProviders, &mr); stop {
			t.Fatalf("row %d: two empty-response quality failures must not abort the benchmark run (skip_reason=%q)", row, mr.SkipReason)
		}
	}
	if mr.Skipped {
		t.Fatalf("expected run not to be skipped, got skip_reason=%q", mr.SkipReason)
	}
}
