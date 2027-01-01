// Code organization: part of package agent, split by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// A turn's diagnostic events answer one question after the fact: where did the time go? The
// answer is derived by subtraction -- total, minus the model's inference, minus what the
// framework waited on, is the framework's own cost, and the release soak's latency gate asserts
// exactly that residue.
//
// Subtraction only works if every event's duration_ms means the same thing. It does not come for
// free: a bare milestone has no measured span, so the recorder synthesizes one as the gap since
// the previous event ended. That is right for a framework stage, whose gap IS its cost, and
// wrong for any event that concludes work the framework was merely WAITING on -- a tool running,
// an operator deciding. Those must carry their own measured elapsed, so the wait lands on the
// thing that did it and the next milestone's gap starts after it.
//
// This test pins that distinction at the site where the waited-on work is the tool's. It asserts
// the recorder PATH, not a duration, because the path is what fixes the meaning: a bare
// RecordEvent here silently re-bills the wait to the framework, and nothing downstream can tell
// that it happened.
//
// There used to be a second site: the synchronous approval gate, which billed the OPERATOR's
// think time. That gate is gone. Yield-resume frees the turn at a gated call, so no operator
// wait happens inside a turn and there is nothing left to mis-bill.

func TestRecordToolExecution_BillsTheToolsTimeToTheTool(t *testing.T) {
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	loop := &Loop{}

	const toolMs = 800
	loop.recordToolExecution(ctx, ToolExecutionRecord{
		TurnID: "t1", ToolCallID: "tc1", ToolName: "glob_files",
		Status: "success", DurationMs: toolMs,
	})

	ev := findObserverEvent(t, obs, "tool_call_finished")
	if !ev.timed {
		t.Fatal("tool_call_finished was recorded as a bare milestone, so its duration_ms is the " +
			"gap since the previous event -- which is the tool's own execution time. Anything " +
			"summing duration_ms by event_type then bills tool time to the framework, or reports " +
			"a tool that took no time at all when the gap collapses to zero.")
	}
	elapsed := time.Since(ev.started)
	if elapsed < toolMs*time.Millisecond || elapsed > (toolMs+2000)*time.Millisecond {
		t.Errorf("event start is %v ago; it must be the tool's measured %dms, so duration_ms is "+
			"the tool's cost and the next milestone's gap begins at the tool's end", elapsed, toolMs)
	}
}

// findObserverEvent returns the single recorded event of the given type, failing if it is absent.
func findObserverEvent(t *testing.T, obs *recordingObserver, eventType string) observerEvent {
	t.Helper()
	for _, ev := range obs.snapshot() {
		if ev.eventType == eventType {
			return ev
		}
	}
	t.Fatalf("no %s event was recorded; got %v", eventType, observerEventTypes(obs))
	return observerEvent{}
}

func observerEventTypes(obs *recordingObserver) []string {
	var out []string
	for _, ev := range obs.snapshot() {
		out = append(out, ev.eventType)
	}
	return out
}
