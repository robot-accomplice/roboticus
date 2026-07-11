package agent

import (
	"context"
	"errors"
	"testing"

	"roboticus/internal/llm"
)

type erroringToolCallRecorder struct{}

func (erroringToolCallRecorder) RecordToolExecution(_ context.Context, _ ToolExecutionRecord) error {
	return errors.New("database is locked (5)")
}

// TestRecordToolExecution_SurfacesPersistFailure proves a lost tool_calls row is not a
// silent undercount: when the recorder fails to persist a completed tool call, the turn
// diagnostic trail must carry a tool_call_record_persist_failed event so the recording
// gap is reconstructable from state (Rule 14 / no-silent-failures), not buried in a log.
func TestRecordToolExecution_SurfacesPersistFailure(t *testing.T) {
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	l := &Loop{recorder: erroringToolCallRecorder{}}

	l.recordToolExecution(ctx, ToolExecutionRecord{ToolCallID: "1", ToolName: "bash", Status: "success"})

	var found bool
	for _, e := range obs.events {
		if e.eventType != "tool_call_record_persist_failed" {
			continue
		}
		found = true
		if e.status != "error" {
			t.Fatalf("persist-failed status = %q, want error", e.status)
		}
		if s, _ := e.details["error"].(string); s == "" {
			t.Fatalf("persist-failed event must carry the error detail: %+v", e.details)
		}
	}
	if !found {
		t.Fatal("a failed tool_calls persist must surface a tool_call_record_persist_failed event, not just a log line")
	}
}

// TestRecordToolExecution_NoPersistEventOnSuccess proves the fail-loud event fires only
// on a real persistence failure — a normal successful record must not emit it.
func TestRecordToolExecution_NoPersistEventOnSuccess(t *testing.T) {
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	l := &Loop{recorder: &recordingToolCallRecorder{}}

	l.recordToolExecution(ctx, ToolExecutionRecord{ToolCallID: "1", ToolName: "bash", Status: "success"})

	for _, e := range obs.events {
		if e.eventType == "tool_call_record_persist_failed" {
			t.Fatalf("persist-failed event fired on a successful record: %+v", e.details)
		}
	}
}
