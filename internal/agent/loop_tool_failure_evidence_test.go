package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// A FAILED tool call must record what it was asked to do and why it refused.
//
// MEASURED 2026-08-04. Qwen2.5-Coder-7B's CODING score collapsed between two exercise runs.
// Every failing turn's write_file errored in 0-1ms -- validation, before any I/O -- and the
// entire recorded event was:
//
//	{"duration_ms":1,"status":"error","tool_call_id":"...","tool_name":"write_file"}
//
// No arguments. No error. So the path the model tried to write, and the reason the sandbox
// refused it, are nowhere in recorded state.
//
// WHAT THAT COST. The only substantive text left was the MODEL's own account: "It seems there's
// a configuration issue with the allowed_paths setting." That narration became the best available
// evidence and it misdirected the diagnosis -- allowed_paths was fine; ResolvePath already treats
// the workspace root as implicitly allowed. The real rejected path is still unknown.
//
// The operator's rule from that episode: the model's account of its own failure is NEVER
// evidence, and when it is all that remains, the missing instrument IS the finding. This is that
// instrument. Everything it needs was already on ToolExecutionRecord (Input is redacted for
// durable storage; Output carries the refusal) and was simply not put on the event.
//
// Recorded on FAILURE only: a successful call's arguments are already in state.db tool_calls, and
// copying every payload onto every event would bloat the trail that makes failures findable.

type capturingObserver struct{ events []map[string]any }

func (c *capturingObserver) RecordEvent(name, status, op, user string, details map[string]any) string {
	d := map[string]any{"_name": name, "_status": status}
	for k, v := range details {
		d[k] = v
	}
	c.events = append(c.events, d)
	return ""
}
func (c *capturingObserver) RecordTimedEvent(name, status, op, user string, _ time.Time, _ string, details map[string]any) string {
	return c.RecordEvent(name, status, op, user, details)
}
func (c *capturingObserver) IncrementSummaryCounter(string, int) {}
func (c *capturingObserver) SetSummaryField(string, any)         {}

func (c *capturingObserver) toolEvent(t *testing.T) map[string]any {
	t.Helper()
	for _, e := range c.events {
		if e["_name"] == "tool_call_finished" {
			return e
		}
	}
	t.Fatal("no tool_call_finished event recorded")
	return nil
}

func TestRecordToolExecution_FailureCarriesArgsAndReason(t *testing.T) {
	obs := &capturingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	(&Loop{}).recordToolExecution(ctx, ToolExecutionRecord{
		ToolCallID: "call-1",
		ToolName:   "write_file",
		Input:      `{"path":"/Users/jon/.roboticus/workspace/Desktop/RLDecode.go","content":"package main"}`,
		Output:     "absolute paths must be in allowed_paths list",
		Status:     "error",
		DurationMs: 1,
	})

	ev := obs.toolEvent(t)

	input, _ := ev["tool_input"].(string)
	if !strings.Contains(input, "RLDecode.go") {
		t.Errorf("the failed call records no arguments (tool_input=%q).\n\nWithout the path it was "+
			"asked to write, a sandbox refusal cannot be told from a disk error, and the only "+
			"remaining account of the failure is the model's own narration -- which is not evidence.",
			input)
	}
	reason, _ := ev["error"].(string)
	if !strings.Contains(reason, "allowed_paths") {
		t.Errorf("the failed call records no reason (error=%q): status=error alone says a tool "+
			"refused without saying why, which is the gap that made this undiagnosable", reason)
	}
}

// TestRecordToolExecution_SuccessStaysLean is the control. Success payloads are already in
// state.db tool_calls; copying them onto every event would bury the failures.
func TestRecordToolExecution_SuccessStaysLean(t *testing.T) {
	obs := &capturingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	(&Loop{}).recordToolExecution(ctx, ToolExecutionRecord{
		ToolCallID: "call-2",
		ToolName:   "write_file",
		Input:      `{"path":"ok.go","content":"package main"}`,
		Output:     "wrote 12 bytes",
		Status:     "success",
		DurationMs: 4,
	})

	ev := obs.toolEvent(t)
	if _, present := ev["tool_input"]; present {
		t.Error("a successful call carries its arguments onto the event; that payload is already " +
			"in state.db tool_calls and only dilutes the diagnostic trail")
	}
	if _, present := ev["error"]; present {
		t.Error("a successful call recorded an error field")
	}
}

// TestRecordToolExecution_RedactionSurvives. Input reaches the event through the same redaction
// applied to durable storage; a diagnostic must not become the place secrets leak.
func TestRecordToolExecution_RedactionSurvives(t *testing.T) {
	obs := &capturingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	(&Loop{}).recordToolExecution(ctx, ToolExecutionRecord{
		ToolCallID: "call-3",
		ToolName:   "http_fetch",
		Input:      `{"url":"https://x.test","headers":{"Authorization":"Bearer sk-live-ABCDEFGHIJKLMNOP"}}`,
		Output:     "401 unauthorized",
		Status:     "error",
		DurationMs: 2,
	})

	input, _ := obs.toolEvent(t)["tool_input"].(string)
	if strings.Contains(input, "sk-live-ABCDEFGHIJKLMNOP") {
		t.Errorf("a credential reached the diagnostic event verbatim: %q", input)
	}
}
