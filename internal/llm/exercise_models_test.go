package llm

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/modelstate"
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

func TestFormatExerciseProgressPrefixAlignsSelectors(t *testing.T) {
	execution := formatExerciseProgressPrefix(1, 35, ExercisePrompt{Intent: IntentExecution, Complexity: ComplexityTrivial})
	memory := formatExerciseProgressPrefix(5, 35, ExercisePrompt{Intent: IntentMemoryRecall, Complexity: ComplexityTrivial})

	if strings.Contains(execution, "...") || strings.Contains(memory, "...") {
		t.Fatalf("prefix should not render a floating ellipsis column:\n%q\n%q", execution, memory)
	}
	if strings.Index(execution, "EXECUTION:C0") != strings.Index(memory, "MEMORY_RECALL:C0") {
		t.Fatalf("prompt selectors are not column-aligned:\n%q\n%q", execution, memory)
	}

	early := formatExerciseProgressPrefix(1, 135, ExercisePrompt{Intent: IntentExecution, Complexity: ComplexityTrivial})
	late := formatExerciseProgressPrefix(135, 135, ExercisePrompt{Intent: IntentExecution, Complexity: ComplexityTrivial})
	if strings.Index(early, "EXECUTION:C0") != strings.Index(late, "EXECUTION:C0") {
		t.Fatalf("wide prompt counters are not column-aligned:\n%q\n%q", early, late)
	}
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
	want := "Look up how many sessions were created today by querying the database."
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
	if dispatched[1] != "In Go, what does `len(slice)` return when the slice is nil?" {
		t.Fatalf("second prompt = %q, want CODING:C0", dispatched[1])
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

// TestExerciseModels_DispatchesWarmupThenMatrix is the core orchestration
// invariant: for each model, warm-up runs first, then the scored matrix
// runs N iterations × matrix-length times. No interleaving, no
// warm-up-in-the-middle, no skipping warm-up.
func TestExerciseModels_DispatchesWarmupThenMatrix(t *testing.T) {
	// Track call ordering via a composite log so we can see interleaving.
	var callLog []string

	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		callLog = append(callLog, "warmup:"+model)
		return WarmupResult{LatencyMs: 50}
	}
	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		snippet := content
		if len(snippet) > 10 {
			snippet = snippet[:10]
		}
		callLog = append(callLog, "prompt:"+model+":"+snippet)
		return PromptDispatch{ResponseText: "ok response", LatencyMs: 100}, nil
	}

	req := ExerciseRequest{
		Models:       []string{"m1", "m2"},
		Iterations:   1,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
		Progress:     &bytes.Buffer{},
	}

	_, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}

	// Expected structure: for each model, exactly 2 warmup calls (cold +
	// warm-transition) before any prompt call, and then len(ExerciseMatrix)
	// prompt calls, all with the same model tag.
	matrixLen := len(ExerciseMatrix)
	if matrixLen == 0 {
		t.Skip("ExerciseMatrix is empty in this build; skipping dispatch ordering check")
	}

	i := 0
	for _, model := range []string{"m1", "m2"} {
		// Two warm-up calls first.
		for w := 0; w < 2; w++ {
			if i >= len(callLog) || callLog[i] != "warmup:"+model {
				t.Fatalf("at index %d: expected warmup:%s; got %q (full log: %v)", i, model, callLog[i], callLog)
			}
			i++
		}
		// Then matrixLen prompt calls, all with this model.
		for p := 0; p < matrixLen; p++ {
			if i >= len(callLog) {
				t.Fatalf("call log ended early at index %d; expected %d prompt calls for %s", i, matrixLen, model)
			}
			if !strings.HasPrefix(callLog[i], "prompt:"+model+":") {
				t.Fatalf("at index %d: expected prompt:%s:*; got %q", i, model, callLog[i])
			}
			i++
		}
	}
}

// TestExerciseModels_IterationsMultiplier confirms -n N produces
// N × matrix-length scored calls, not N + matrix-length or other
// off-by-one shapes.
func TestExerciseModels_IterationsMultiplier(t *testing.T) {
	calls := 0
	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		calls++
		return PromptDispatch{ResponseText: "ok", LatencyMs: 1}, nil
	}
	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		return WarmupResult{LatencyMs: 1}
	}

	const iterations = 3
	req := ExerciseRequest{
		Models:       []string{"m"},
		Iterations:   iterations,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}
	_, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}

	want := iterations * len(ExerciseMatrix)
	if calls != want {
		t.Fatalf("prompt calls = %d; want iterations(%d) × matrix(%d) = %d", calls, iterations, len(ExerciseMatrix), want)
	}
}

// TestExerciseModels_SkipsWarmupForCloudModels pins the IsLocal-driven
// warm-up skip: cloud models get zero warm-up calls, local models get
// two.
func TestExerciseModels_SkipsWarmupForCloudModels(t *testing.T) {
	warmupCalls := 0
	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		warmupCalls++
		return WarmupResult{LatencyMs: 1}
	}
	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		return PromptDispatch{ResponseText: "ok", LatencyMs: 1}, nil
	}

	req := ExerciseRequest{
		Models:       []string{"cloud-model", "local-model"},
		Iterations:   1,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		IsLocal:      func(m string) bool { return m == "local-model" },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	_, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	// Only local-model should have triggered warm-up (2 calls).
	if warmupCalls != 2 {
		t.Fatalf("warmup calls = %d; want 2 (cloud model must skip warmup)", warmupCalls)
	}
}

// TestExerciseModels_CapturesTransportErrors pins the failure-counting
// contract: a transport error surfaces on the per-model Fail counter
// and is passed through to the OnPrompt callback, NOT returned as an
// orchestrator-level error. Individual call failures are DATA.
func TestExerciseModels_CapturesTransportErrors(t *testing.T) {
	promptSender := func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error) {
		return PromptDispatch{}, errString("simulated transport failure")
	}
	warmupSender := func(ctx context.Context, model string, timeout time.Duration) WarmupResult {
		return WarmupResult{LatencyMs: 1}
	}

	var seenErrs int
	onPrompt := func(o PromptOutcome) {
		if o.Err != nil {
			seenErrs++
		}
	}

	req := ExerciseRequest{
		Models:       []string{"broken-model"},
		Iterations:   1,
		SendPrompt:   promptSender,
		SendWarmup:   warmupSender,
		OnPrompt:     onPrompt,
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}

	report, err := ExerciseModels(context.Background(), req)
	if err != nil {
		t.Fatalf("ExerciseModels should NOT return an error for per-prompt failures; got %v", err)
	}
	if len(report.Models) != 1 {
		t.Fatalf("want 1 model result; got %d", len(report.Models))
	}
	mr := report.Models[0]
	if mr.Pass != 0 {
		t.Fatalf("pass = %d; want 0 (every call failed)", mr.Pass)
	}
	if mr.Fail != len(ExerciseMatrix) {
		t.Fatalf("fail = %d; want %d (every prompt should have failed)", mr.Fail, len(ExerciseMatrix))
	}
	if seenErrs != len(ExerciseMatrix) {
		t.Fatalf("OnPrompt saw %d errors; want %d", seenErrs, len(ExerciseMatrix))
	}
	if mr.AvgQuality != 0 {
		t.Fatalf("avg quality = %.2f; want 0 when every prompt failed", mr.AvgQuality)
	}
	if len(mr.IntentQuality) != 0 {
		t.Fatalf("transport failures should not count as efficacy evidence: %#v", mr.IntentQuality)
	}
}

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
