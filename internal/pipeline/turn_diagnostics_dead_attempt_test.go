package pipeline

import (
	"testing"
	"time"
)

// A turn killed while a model call is still in flight loses the duration of the call that
// killed it, which is the one number that explains the failure.
//
// MEASURED 2026-08-03, baseline-primary soak, long_mixed_topic_continuity. The recorded row:
//
//	status=degraded  inference_attempts=1  tool_call_count=0
//	total_ms=301117  total_inference_ms=0
//
// 301 seconds of wall clock and zero milliseconds of inference. TotalInferenceMs accumulates
// only in the "model_attempt_finished" branch, so an attempt cut short by the 300s local-call
// timeout (internal/llm/client.go defaultLocalCallTimeout) never contributes anything at all.
//
// The consequence is not cosmetic. Reading that row, "0 ms of inference across 301 s" invites
// exactly the wrong conclusion -- that the time went somewhere other than the model -- and it
// took a full session-wide comparison to establish that the turn had simply been killed
// mid-call. Two separate triage passes misattributed this scenario before that landed.
//
// The recorder already holds what is needed: activeAttempt.Started is stamped at
// model_attempt_started and the attempt is only cleared when it FINISHES. An attempt still
// active at flush time is, by definition, one that never finished.
func TestDiagnostics_AttemptKilledInFlightStillRecordsItsElapsedTime(t *testing.T) {
	r := NewTurnDiagnosticsRecorder("sess-dead", "turn-dead", "api")

	// A model call starts and never finishes: the shape of a call killed by the timeout.
	r.RecordEvent("model_attempt_started", "running", "trying a candidate model",
		"The system is trying one candidate model for this turn.",
		map[string]any{"provider": "bundled-llama.cpp", "model": "qwen3-30b-a3b",
			"model_call_purpose": "initial_answer"})

	// Stand in for the ~300s the real call burned before it was cut off.
	r.forceActiveAttemptStartedForTest(time.Now().Add(-300 * time.Second))

	summary, _, _ := r.SnapshotForFlush("degraded")

	if summary.TotalInferenceMs == 0 {
		t.Fatalf("a turn whose only model call was killed in flight recorded total_inference_ms=0 "+
			"against total_ms=%d.\n\nThe attempt that consumed the turn leaves no trace, so the "+
			"recorded state cannot distinguish 'the model call ran long and was cut off' from "+
			"'the time went somewhere else entirely'. That ambiguity misdirected two triage passes.",
			summary.TotalMs)
	}
	// It must be the real elapsed time, not a token nonzero.
	if summary.TotalInferenceMs < 290_000 {
		t.Errorf("recorded %d ms for an attempt that ran ~300000 ms: the figure has to be the "+
			"attempt's actual elapsed time or it is a different kind of lie", summary.TotalInferenceMs)
	}
	// MaxAttemptMs drives the latency RCA path and must see it too.
	if summary.MaxAttemptMs < 290_000 {
		t.Errorf("max_attempt_ms = %d: the longest attempt of the turn is the one that killed it, "+
			"so it must be visible as the maximum", summary.MaxAttemptMs)
	}
}

// TestDiagnostics_FinishedAttemptIsNotDoubleCounted is the control. The fix must not add the
// in-flight estimate on top of a duration the finish branch already recorded.
func TestDiagnostics_FinishedAttemptIsNotDoubleCounted(t *testing.T) {
	r := NewTurnDiagnosticsRecorder("sess-ok", "turn-ok", "api")
	r.RecordEvent("model_attempt_started", "running", "trying a candidate model", "",
		map[string]any{"provider": "p", "model": "m", "model_call_purpose": "initial_answer"})
	r.forceActiveAttemptStartedForTest(time.Now().Add(-300 * time.Second))
	r.RecordEvent("model_attempt_finished", "ok", "candidate completed", "",
		map[string]any{"latency_ms": 1500, "tokens_in": 10, "tokens_out": 20})

	summary, _, _ := r.SnapshotForFlush("ok")

	if summary.TotalInferenceMs != 1500 {
		t.Errorf("total_inference_ms = %d, want exactly 1500: a completed attempt reports its own "+
			"latency and the in-flight estimate must not be added to it", summary.TotalInferenceMs)
	}
}

// TestDiagnostics_NoAttemptRecordsNothing. A turn that never called a model must stay at zero;
// the fix must not manufacture inference time out of an empty attempt slot.
func TestDiagnostics_NoAttemptRecordsNothing(t *testing.T) {
	r := NewTurnDiagnosticsRecorder("sess-none", "turn-none", "api")
	summary, _, _ := r.SnapshotForFlush("ok")
	if summary.TotalInferenceMs != 0 {
		t.Errorf("total_inference_ms = %d for a turn with no model call, want 0", summary.TotalInferenceMs)
	}
}

// forceActiveAttemptStartedForTest backdates the in-flight attempt so a test can express "this
// call has been running for N seconds" without sleeping. Defined in the test file so no
// test-only accessor leaks into the production type.
func (r *TurnDiagnosticsRecorder) forceActiveAttemptStartedForTest(at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activeAttempt != nil {
		r.activeAttempt.Started = at
	}
}
