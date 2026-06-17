// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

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
