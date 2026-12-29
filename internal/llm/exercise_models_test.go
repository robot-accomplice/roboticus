package llm

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

// fakeSender returns the same canned response every time. Records all
// dispatched prompts in order so tests can inspect call patterns.
type fakeSender struct {
	response  string
	latencyMs int64
	err       error
	prompts   []string // captured, in dispatch order
	model     string   // captured: should stay consistent per call
}

func (f *fakeSender) promptSender(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
	f.prompts = append(f.prompts, content)
	f.model = model
	return PromptDispatch{ResponseText: f.response, LatencyMs: f.latencyMs}, f.err
}

func (f *fakeSender) warmupSender(ctx context.Context, model string, timeout time.Duration) WarmupResult {
	return WarmupResult{LatencyMs: f.latencyMs}
}

// TestExerciseModels_Rejects_EmptyInputs pins the validation contract.
// A usage mistake (nil sender, empty list) MUST error — not silently
// produce an empty report or nil-deref. These are caller bugs, not
// data conditions.
func TestExerciseModels_Rejects_EmptyInputs(t *testing.T) {
	f := &fakeSender{response: "ok", latencyMs: 100}
	base := ExerciseRequest{
		Models:       []string{"m"},
		SendPrompt:   f.promptSender,
		SendWarmup:   f.warmupSender,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	cases := []struct {
		name   string
		mutate func(*ExerciseRequest)
		wantIn string
	}{
		{"empty models", func(r *ExerciseRequest) { r.Models = nil }, "Models list is empty"},
		{"nil SendPrompt", func(r *ExerciseRequest) { r.SendPrompt = nil }, "SendPrompt is required"},
		{"nil SendWarmup", func(r *ExerciseRequest) { r.SendWarmup = nil }, "SendWarmup is required"},
		{"nil IsLocal", func(r *ExerciseRequest) { r.IsLocal = nil }, "IsLocal is required"},
		{"nil ModelTimeout", func(r *ExerciseRequest) { r.ModelTimeout = nil }, "ModelTimeout is required"},
		{"invalid intent filter", func(r *ExerciseRequest) {
			invalid := IntentClass(999)
			r.IntentFilter = &invalid
		}, "invalid IntentFilter"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := base
			tc.mutate(&req)
			_, err := ExerciseModels(context.Background(), req)
			if err == nil {
				t.Fatalf("expected error containing %q; got nil", tc.wantIn)
			}
			if !strings.Contains(err.Error(), tc.wantIn) {
				t.Fatalf("error = %q; want substring %q", err.Error(), tc.wantIn)
			}
		})
	}
}

func TestExerciseModels_FiltersToSingleIntent(t *testing.T) {
	calls := 0
	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		calls++
		return PromptDispatch{ResponseText: "ok", LatencyMs: 1}, nil
	}
	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		return WarmupResult{LatencyMs: 1}
	}
	intent := IntentToolUse

	req := ExerciseRequest{
		Models:       []string{"m"},
		IntentFilter: &intent,
		Iterations:   2,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	report, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}

	expectedPrompts := len(filterExerciseMatrix(intent)) * req.Iterations
	if calls != expectedPrompts {
		t.Fatalf("prompt calls = %d, want %d", calls, expectedPrompts)
	}
	if len(report.Models) != 1 {
		t.Fatalf("model results = %d, want 1", len(report.Models))
	}
	if len(report.Models[0].IntentQuality) != 1 {
		t.Fatalf("intent quality entries = %d, want 1", len(report.Models[0].IntentQuality))
	}
	if _, ok := report.Models[0].IntentQuality[intent.String()]; !ok {
		t.Fatalf("missing intent quality for %s", intent.String())
	}
	if got := report.Models[0].IntentAttempts[intent.String()]; got != expectedPrompts {
		t.Fatalf("intent attempts = %d, want %d", got, expectedPrompts)
	}
	if got := report.Models[0].IntentEfficacyCounts[intent.String()]; got != expectedPrompts {
		t.Fatalf("intent efficacy count = %d, want %d", got, expectedPrompts)
	}
}

func TestExerciseModels_FiltersToExactPromptRow(t *testing.T) {
	var dispatched []string
	req := ExerciseRequest{
		Models:       []string{"m"},
		PromptFilter: "TOOL_USE:C2",
		Iterations:   1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			dispatched = append(dispatched, content)
			return PromptDispatch{ResponseText: "4", LatencyMs: 1}, nil
		},
		SendWarmup:   func(context.Context, string, time.Duration) WarmupResult { return WarmupResult{LatencyMs: 1} },
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	report, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if len(dispatched) != 1 {
		t.Fatalf("dispatched prompts = %d, want 1", len(dispatched))
	}
	want := "Query the agent-owned database table bench_sessions using query_table and report how many rows have created_today = 1."
	if dispatched[0] != want {
		t.Fatalf("dispatched prompt = %q, want %q", dispatched[0], want)
	}
	if got := report.Models[0].Pass + report.Models[0].Fail; got != 1 {
		t.Fatalf("scored rows = %d, want 1", got)
	}
}

func TestExerciseModels_FiltersToExactPromptRows(t *testing.T) {
	var dispatched []string
	req := ExerciseRequest{
		Models:        []string{"m"},
		PromptFilters: []string{"TOOL_USE:C0", "CODING:C0"},
		Iterations:    1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			dispatched = append(dispatched, content)
			return PromptDispatch{ResponseText: "4", LatencyMs: 1}, nil
		},
		SendWarmup:   func(context.Context, string, time.Duration) WarmupResult { return WarmupResult{LatencyMs: 1} },
		IsLocal:      func(string) bool { return false },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	report, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if len(dispatched) != 2 {
		t.Fatalf("dispatched prompts = %d, want 2", len(dispatched))
	}
	if dispatched[0] != "What is 2 + 2?" {
		t.Fatalf("first prompt = %q, want TOOL_USE:C0", dispatched[0])
	}
	// A CODING prompt is dispatched with the delivery contract appended at
	// model-presentation (ModelFacingPrompt), so assert the CODING:C0 row was
	// selected via its bare-prompt prefix rather than exact equality.
	const codingC0 = "Write a Go function `func Upper(s string) string` that returns s with every ASCII letter uppercased (non-letters unchanged). Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block."
	if !strings.HasPrefix(dispatched[1], codingC0) {
		t.Fatalf("second prompt = %q, want CODING:C0 (prefix)", dispatched[1])
	}
	if got := report.Models[0].Pass + report.Models[0].Fail; got != 2 {
		t.Fatalf("scored rows = %d, want 2", got)
	}
}

func TestExerciseModels_WarmupSkipBypassesLocalWarmup(t *testing.T) {
	warmups := 0
	req := ExerciseRequest{
		Models:       []string{"local-model"},
		PromptFilter: "TOOL_USE:C0",
		Iterations:   1,
		SendPrompt: func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
			return PromptDispatch{ResponseText: "4", LatencyMs: 1}, nil
		},
		SendWarmup: func(context.Context, string, time.Duration) WarmupResult {
			warmups++
			return WarmupResult{LatencyMs: 1}
		},
		WarmupMode:   ExerciseWarmupSkip,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	report, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if warmups != 0 {
		t.Fatalf("warmup calls = %d, want 0", warmups)
	}
	if !report.Models[0].Warmup.Skipped {
		t.Fatalf("warmup should be marked skipped")
	}
}

func TestExerciseModels_SkipsModelAfterFailedLocalWarmup(t *testing.T) {
	var progress bytes.Buffer
	promptCalls := 0
	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models: []string{"ollama/broken"},
		SendPrompt: func(context.Context, string, string, time.Duration) (PromptDispatch, error) {
			promptCalls++
			return PromptDispatch{ResponseText: "ok", LatencyMs: 1}, nil
		},
		SendWarmup: func(context.Context, string, time.Duration) WarmupResult {
			return WarmupResult{LatencyMs: 1, Err: errString(`provider ollama returned 500: {"error":{"message":"model runner has unexpectedly stopped","type":"api_error"}}`)}
		},
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
		Progress:     &progress,
	})
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if promptCalls != 0 {
		t.Fatalf("prompt calls = %d, want 0 after failed local warmup", promptCalls)
	}
	if len(report.Models) != 1 || !report.Models[0].Skipped || report.Models[0].SkipReason != "model unreachable" {
		t.Fatalf("model was not marked unreachable/skipped: %#v", report.Models)
	}
	if !strings.Contains(progress.String(), "model unreachable") {
		t.Fatalf("progress did not explain unreachable model:\n%s", progress.String())
	}
	if strings.Contains(progress.String(), `{"error"`) {
		t.Fatalf("warmup output leaked raw provider JSON:\n%s", progress.String())
	}
}

func TestExerciseModels_SkipsRemainingRowsAfterConsecutiveUnreachableFailures(t *testing.T) {
	original := ExerciseMatrix
	ExerciseMatrix = []ExercisePrompt{
		{Prompt: "one", Intent: IntentExecution, Complexity: ComplexityTrivial},
		{Prompt: "two", Intent: IntentExecution, Complexity: ComplexityTrivial},
		{Prompt: "three", Intent: IntentExecution, Complexity: ComplexityTrivial},
	}
	defer func() { ExerciseMatrix = original }()

	var progress bytes.Buffer
	promptCalls := 0
	report, err := ExerciseModels(context.Background(), ExerciseRequest{
		Models:     []string{"ollama/broken"},
		Iterations: 1,
		SendPrompt: func(context.Context, string, string, time.Duration) (PromptDispatch, error) {
			promptCalls++
			return PromptDispatch{LatencyMs: 10}, errString("connection refused")
		},
		SendWarmup:   func(context.Context, string, time.Duration) WarmupResult { return WarmupResult{LatencyMs: 1} },
		WarmupMode:   ExerciseWarmupSkip,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
		Progress:     &progress,
	})
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if promptCalls != 2 {
		t.Fatalf("prompt calls = %d, want two consecutive unreachable failures only", promptCalls)
	}
	got := report.Models[0]
	if !got.Skipped || got.SkipReason != "model unreachable" {
		t.Fatalf("model skip = %v reason %q, want model unreachable", got.Skipped, got.SkipReason)
	}
	if got.Fail != 2 {
		t.Fatalf("fail count = %d, want 2 recorded failures before skip", got.Fail)
	}
}

func TestExerciseModels_SharedLocalProviderUnreachableStateSkipsLaterCalls(t *testing.T) {
	var progress bytes.Buffer
	unreachableLocalProviders := make(map[string]struct{})
	promptCalls := 0
	warmupCalls := 0
	base := ExerciseRequest{
		SendPrompt: func(context.Context, string, string, time.Duration) (PromptDispatch, error) {
			promptCalls++
			return PromptDispatch{ResponseText: "ok", LatencyMs: 1}, nil
		},
		SendWarmup: func(context.Context, string, time.Duration) WarmupResult {
			warmupCalls++
			return WarmupResult{LatencyMs: 1, Err: errString("connection refused")}
		},
		IsLocal:                   func(string) bool { return true },
		ModelTimeout:              func(string) time.Duration { return time.Second },
		Progress:                  &progress,
		UnreachableLocalProviders: unreachableLocalProviders,
	}

	first := base
	first.Models = []string{"ollama/broken-a"}
	firstReport, err := ExerciseModels(context.Background(), first)
	if err != nil {
		t.Fatalf("first ExerciseModels: %v", err)
	}
	if len(firstReport.Models) != 1 || !firstReport.Models[0].Skipped {
		t.Fatalf("first report did not mark model skipped: %#v", firstReport.Models)
	}
	if warmupCalls != 2 {
		t.Fatalf("warmup calls after first model = %d, want 2", warmupCalls)
	}

	second := base
	second.Models = []string{"ollama/broken-b"}
	secondReport, err := ExerciseModels(context.Background(), second)
	if err != nil {
		t.Fatalf("second ExerciseModels: %v", err)
	}
	if promptCalls != 0 {
		t.Fatalf("prompt calls = %d, want 0 when provider was already blocked", promptCalls)
	}
	if warmupCalls != 2 {
		t.Fatalf("warmup calls after second model = %d, want still 2", warmupCalls)
	}
	if len(secondReport.Models) != 1 || !secondReport.Models[0].Skipped || secondReport.Models[0].SkipReason != "model unreachable" {
		t.Fatalf("second report did not skip later provider model: %#v", secondReport.Models)
	}
	if !strings.Contains(progress.String(), "already reported model unreachable") {
		t.Fatalf("progress did not explain provider-level skip:\n%s", progress.String())
	}
}

// TestExerciseModels_CarriesToolFaultsToEveryOutcome proves the framework-fault evidence
// survives the whole exercise path, not just the ledger read that produced it.
//
// The chain it protects: the tool ledger records a refused write -> TurnToolEvidenceFromStore
// collects it -> PromptDispatch.ToolFaults -> PromptOutcome.ToolFaults -> whatever decides
// whether a low score belongs to the model. Every hop is a place the evidence was previously
// dropped, and the collector test alone cannot show the hops are connected.
//
// It asserts on the SCORED path deliberately. An infrastructure outcome class is already
// excluded from the scorecard by ledgervocab.ExerciseInfraFailureClasses, so those rows never poisoned a
// baseline. The dangerous row is the one that scores normally while a framework fault is what
// actually produced the score -- which is how a CODING baseline fell to 0.21 and was recorded as
// the model's quality.
func TestExerciseModels_CarriesToolFaultsToEveryOutcome(t *testing.T) {
	fault := ToolFault{
		ToolName:   "write_file",
		Status:     "error",
		Output:     "absolute paths must be in allowed_paths list",
		DurationMs: 0,
	}
	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		// A perfectly ordinary-looking answer. The row scores; nothing about the RESPONSE
		// says the framework refused the write the prompt asked for.
		return PromptDispatch{ResponseText: "Done.", LatencyMs: 1, ToolFaults: []ToolFault{fault}}, nil
	}
	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		return WarmupResult{LatencyMs: 1}
	}
	intent := IntentToolUse

	var seen []PromptOutcome
	req := ExerciseRequest{
		Models:       []string{"m"},
		IntentFilter: &intent,
		Iterations:   1,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
		OnPrompt:     func(o PromptOutcome) { seen = append(seen, o) },
	}

	if _, err := ExerciseModels(context.Background(), req); err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if len(seen) == 0 {
		t.Fatal("no prompt outcomes observed; the test cannot say anything about them")
	}
	for _, o := range seen {
		if len(o.ToolFaults) != 1 {
			t.Fatalf("prompt %d carried %d tool faults, want 1: the dispatch reported a refused "+
				"write and the outcome must not silently drop it", o.PromptIndex, len(o.ToolFaults))
		}
		if o.ToolFaults[0] != fault {
			t.Errorf("prompt %d altered the evidence in transit: got %+v, want %+v",
				o.PromptIndex, o.ToolFaults[0], fault)
		}
	}
}
