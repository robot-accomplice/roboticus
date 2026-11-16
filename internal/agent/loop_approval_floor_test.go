package agent

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/agent/policy"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// TestLoop_HardlineFloorBlockNamesTheFloor proves a floor block is reported as a floor block (KOP-375).
//
// The model and the operator both read the result. The blocked_tools text tells the operator to
// remove the tool from blocked_tools, which is wrong advice for a floor block: the tool is not on
// that list and no config change can lift the block. The event must carry its own reason_code so an
// operator can filter floor blocks from blocked_tools and "deny" rules, and so a block that config
// can explain is never confused with one that it cannot.
func TestLoop_HardlineFloorBlockNamesTheFloor(t *testing.T) {
	mock := &mockCompleter{responses: []*llm.Response{
		{ToolCalls: []llm.ToolCall{{
			ID: "call-floor", Type: "function",
			Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"rm -rf /"}`},
		}}},
		{Content: "Halted."},
	}}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	recorder := &recordingToolCallRecorder{}
	// An allow rule that names the call: the floor must still decide.
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{Enabled: true, Rules: []policy.ApprovalRule{{
		Name: "too wide", Tool: "bash", Field: "command", Pattern: ".", Action: policy.ApprovalActionAllow,
	}}})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM: mock, Tools: reg, Recorder: recorder, Approvals: approvals,
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-floor", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("clean up")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-floor"), obs)

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bash.calls != 0 {
		t.Fatalf("bash ran %d times, want 0: an allow rule lifted the floor", bash.calls)
	}
	ev := findObserverEvent(t, obs, "tool_call_blocked_by_approval")
	if got := ev.details["reason_code"]; got != "hardline_floor" {
		t.Errorf("reason_code = %v, want hardline_floor", got)
	}
	if got := ev.details["matched_rule"]; got != policy.HardlineRulePrefix+"recursive-delete-root-or-home" {
		t.Errorf("matched_rule = %v, want the floor entry", got)
	}
	if len(recorder.records) != 1 {
		t.Fatalf("recorded %d tool results, want 1", len(recorder.records))
	}
	out := recorder.records[0].Output
	if strings.Contains(out, "blocked_tools") {
		t.Errorf("result tells the operator to edit blocked_tools, which cannot lift a floor block: %q", out)
	}
	if !strings.Contains(out, "recursive-delete-root-or-home") {
		t.Errorf("result does not name the floor entry: %q", out)
	}
}
