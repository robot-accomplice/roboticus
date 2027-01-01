package llm

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/modelstate"
)

func TestWaitForLocalSidecarRecovery_WaitsUntilProbeLeavesUnreachable(t *testing.T) {
	origTimeout, origPoll := localSidecarRecoveryTimeout, localSidecarRecoveryPoll
	localSidecarRecoveryTimeout = 500 * time.Millisecond
	localSidecarRecoveryPoll = 5 * time.Millisecond
	t.Cleanup(func() {
		localSidecarRecoveryTimeout = origTimeout
		localSidecarRecoveryPoll = origPoll
	})

	var calls atomic.Int32
	req := ExerciseRequest{
		SampleModelState: func(_ context.Context, _ string) *modelstate.Snapshot {
			n := calls.Add(1)
			if n < 3 {
				return &modelstate.Snapshot{StateClass: "provider_unreachable"}
			}
			return &modelstate.Snapshot{StateClass: "loaded_ready"}
		},
	}

	waitForLocalSidecarRecovery(context.Background(), req, "bundled-llama.cpp/bundled-local")
	if got := calls.Load(); got != 3 {
		t.Fatalf("SampleModelState calls = %d, want 3 (2 unreachable + 1 recovered)", got)
	}
}

func TestWaitForLocalSidecarRecovery_RespectsBoundedTimeout(t *testing.T) {
	origTimeout, origPoll := localSidecarRecoveryTimeout, localSidecarRecoveryPoll
	localSidecarRecoveryTimeout = 30 * time.Millisecond
	localSidecarRecoveryPoll = 5 * time.Millisecond
	t.Cleanup(func() {
		localSidecarRecoveryTimeout = origTimeout
		localSidecarRecoveryPoll = origPoll
	})

	var calls atomic.Int32
	req := ExerciseRequest{
		SampleModelState: func(_ context.Context, _ string) *modelstate.Snapshot {
			calls.Add(1)
			return &modelstate.Snapshot{StateClass: "provider_unreachable"}
		},
	}

	start := time.Now()
	waitForLocalSidecarRecovery(context.Background(), req, "bundled-llama.cpp/bundled-local")
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("recovery wait exceeded bound: %v", elapsed)
	}
	if calls.Load() < 2 {
		t.Fatalf("expected multiple recovery polls before timeout, got %d", calls.Load())
	}
}
