package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// TestRecordToolExecution_RedactsRegisteredPII proves D2-source: an operator identity/PII literal
// registered from the keystore (RegisterSecretValues, wired at daemon boot) is scrubbed from tool-input
// before it persists, so personal data typed into a form does not land verbatim in state.db tool_calls
// (ABORT AD-8). The keystore is where the operator stores identity facts; this is the chokepoint that
// keeps them out of durable storage.
func TestRecordToolExecution_RedactsRegisteredPII(t *testing.T) {
	agenttools.RegisterSecretValues([]string{"Jonathan Machen"})
	t.Cleanup(func() { agenttools.RegisterSecretValues(nil) }) // reset the shared scrub registry
	rec := &recordingToolCallRecorder{}
	l := &Loop{recorder: rec}
	l.recordToolExecution(context.Background(), ToolExecutionRecord{
		ToolCallID: "c1",
		ToolName:   "browser_type",
		Input:      `{"selector":"#name","text":"Jonathan Machen"}`,
		Status:     "ok",
	})
	if len(rec.records) != 1 {
		t.Fatalf("records = %d, want 1", len(rec.records))
	}
	got := rec.records[0].Input
	if strings.Contains(got, "Jonathan Machen") {
		t.Fatalf("registered operator PII persisted verbatim to durable storage: %q", got)
	}
	if !strings.Contains(got, "[REDACTED:operator-secret]") {
		t.Fatalf("expected operator-secret redaction marker in persisted tool input, got %q", got)
	}
}

// TestRecordToolExecution_RedactsSecretsFromInput proves the D2 tool-input chokepoint: a credential
// (or, once operator profile facts are registered, personal data) in a tool's arguments is scrubbed
// before the record reaches durable storage, so it cannot persist verbatim into state.db, logs, or the
// transcript. The tool already ran with the real args; only the recorded copy is redacted.
func TestRecordToolExecution_RedactsSecretsFromInput(t *testing.T) {
	rec := &recordingToolCallRecorder{}
	l := &Loop{recorder: rec}
	l.recordToolExecution(context.Background(), ToolExecutionRecord{
		ToolCallID: "c1",
		ToolName:   "browser_type",
		Input:      `{"selector":"#t","text":"api_key=sk-abcdef0123456789ABCDEFghij"}`,
		Status:     "ok",
	})
	if len(rec.records) != 1 {
		t.Fatalf("records = %d, want 1", len(rec.records))
	}
	got := rec.records[0].Input
	if strings.Contains(got, "sk-abcdef0123456789ABCDEF") {
		t.Fatalf("tool input persisted a secret verbatim to durable storage: %q", got)
	}
	if !strings.Contains(got, "[REDACTED:") {
		t.Fatalf("expected a redaction marker in the persisted tool input, got %q", got)
	}
}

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
