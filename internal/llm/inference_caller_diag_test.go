package llm

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

// TestLLMCallerContextTag pins the caller-tag round-trip used for inference RCA
// (Rule 14): an untagged context reports no caller; a tagged one reports it.
func TestLLMCallerContextTag(t *testing.T) {
	if got := core.LLMCallerFromCtx(context.Background()); got != "" {
		t.Fatalf("untagged ctx caller = %q, want empty", got)
	}
	ctx := core.WithLLMCaller(context.Background(), "grounding_judge")
	if got := core.LLMCallerFromCtx(ctx); got != "grounding_judge" {
		t.Fatalf("tagged ctx caller = %q, want grounding_judge", got)
	}
}

// TestRecordTerminalInferenceFailureCaller_NoPanic pins that both the tagged and
// the untagged (goroutine-stack-capturing, throttled) paths are safe to call at
// the terminal-failure site. The untagged path is what identifies the background
// driver firing inference outside the pipeline.
func TestRecordTerminalInferenceFailureCaller_NoPanic(t *testing.T) {
	err := core.NewError(core.ErrLLM, "all providers failed")
	recordTerminalInferenceFailureCaller(core.WithLLMCaller(context.Background(), "pipeline"), err)
	recordTerminalInferenceFailureCaller(context.Background(), err) // untagged → stack dump
	recordTerminalInferenceFailureCaller(context.Background(), err) // untagged → throttled
}
