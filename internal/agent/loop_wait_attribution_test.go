// Code organization: part of package agent, split by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"kopos/internal/agent/policy"
	"kopos/internal/core"
	"kopos/internal/llm"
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
// These tests pin that distinction at the two sites where the waited-on work is someone else's.
// They assert the recorder PATH, not a duration, because the path is what fixes the meaning: a
// bare RecordEvent here silently re-bills the wait to the framework, and nothing downstream can
// tell that it happened.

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

func TestAwaitApprovalDecision_DoesNotBillTheOperatorsThinkTimeToTheFramework(t *testing.T) {
	// Both events are emitted after ApprovalManager.Wait returns, i.e. after a human decided. An
	// operator who takes four minutes would otherwise be recorded as four minutes of framework
	// latency -- enough on its own to fail the soak's framework-latency gate, and enough to point
	// an RCA at the framework for time a person spent thinking.
	for _, tc := range []struct {
		name      string
		decide    func(*policy.ApprovalManager, string) error
		wantEvent string
	}{
		{
			name:      "approved",
			decide:    func(m *policy.ApprovalManager, id string) error { return m.Approve(id, "operator") },
			wantEvent: "tool_call_approved",
		},
		{
			name:      "denied",
			decide:    func(m *policy.ApprovalManager, id string) error { return m.Deny(id, "operator", "no") },
			wantEvent: "tool_call_denied_by_approval",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			approvals := policy.NewApprovalManager(policy.ApprovalsConfig{Enabled: true, TimeoutSeconds: 60})
			loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Approvals: approvals})
			obs := &recordingObserver{}
			ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-appr"), obs)
			sess := NewSession("sess-appr", "agent-1", "TestBot")
			call := llm.ToolCall{ID: "tc-appr"}

			const approvalID = "turn-appr:bash:tc-appr"
			done := make(chan struct{})
			go func() {
				defer close(done)
				loop.awaitApprovalDecision(ctx, sess, call, "bash", `{"command":"echo hi"}`)
			}()

			// Stand in for the human, but wait on the OBSERVABLE state rather than a fixed
			// duration: the turn must actually be blocked on the decision before we make it,
			// or the recorded span would be zero-length and prove nothing.
			//
			// Wait for the AWAITING-APPROVAL EVENT, not merely for the approval to be
			// pending. awaitApprovalDecision registers the approval FIRST, records this
			// event, and only then stamps waitStarted. Synchronising on the pending status
			// therefore released this goroutine before the span had opened, so decidedAt
			// could be taken first and the assertion below failed by microseconds -- a race
			// in the test, not record-time stamping in the product. CI caught it on Linux
			// under -race, where the scheduling gap is wide enough to lose.
			require.Eventually(t, func() bool {
				return approvals.Status(approvalID) == policy.ApprovalPending &&
					obs.sawEvent("tool_call_awaiting_approval")
			}, 10*time.Second, 20*time.Millisecond, "the turn never reached the approval wait")

			decidedAt := time.Now()
			if err := tc.decide(approvals, approvalID); err != nil {
				t.Fatalf("decide: %v", err)
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("awaitApprovalDecision did not return after the decision")
			}

			ev := findObserverEvent(t, obs, tc.wantEvent)
			if !ev.timed {
				t.Fatal(tc.wantEvent + " was recorded as a bare milestone, so its duration_ms is " +
					"the gap since the previous event -- the operator's think time, charged to " +
					"the framework")
			}
			// The discriminating assertion, and the reason this needs no artificial think-time:
			// the event's span must not open AFTER the decision was made. Stamping it at RECORD
			// time -- the mistake -- puts the start after the decision and measures nothing.
			// Strict Before would be the sharper check, but it races the OS monotonic-clock
			// granularity: on Windows two reads up to ~15ms apart can be equal (the wait opens
			// genuinely earlier, yet stamps identically), so a tie is a clock artifact, not
			// evidence of record-time stamping.
			if ev.started.After(decidedAt) {
				t.Errorf("event start %v is after the decision at %v; the span must open when "+
					"the wait begins, so the human's time lands on the approval rather than on "+
					"whatever framework stage runs next", ev.started, decidedAt)
			}
		})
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
