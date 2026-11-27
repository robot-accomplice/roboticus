package agent

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/agent/policy"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// WHY THIS TEST EXISTS (KOP-394). On loyd a Slack peer asked for something that needed a tool. The
// operator_only rule denied request_tools, the loop handed the denial back to the model, and the
// model asked again: 4 retries, 100 s, tokens_out=0, and no reply. The denial judged WHO asked, not
// what the call said, so no retry could ever succeed. The turn must end after the denial with one
// plain reply that states it.
func TestLoop_SenderPolicyDenialEndsTheTurnWithOneReply(t *testing.T) {
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	// The second scripted response is the retry loyd saw: the model asks for the same tool again.
	// The mock counts only scripted responses, so a second model call shows as callIdx == 2.
	askBash := func(id string) *llm.Response {
		return &llm.Response{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{
			ID: id, Type: "function",
			Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"echo hi"}`},
		}}}
	}
	llmMock := &mockCompleter{responses: []*llm.Response{askBash("call-1"), askBash("call-2")}}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     llmMock,
		Tools:   reg,
		Policy:  policy.NewEngine(policy.DefaultConfig()),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-peer-denied", "agent-1", "TestBot")
	sess.Authority = core.AuthorityPeer
	sess.SecurityClaim = &core.SecurityClaim{Authority: core.AuthorityPeer, SenderID: "U0PEER", Channel: "slack"}
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("run a command for me")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-peer-denied"), obs)

	reply, err := loop.Run(ctx, sess)
	if err != nil {
		t.Fatalf("a policy denial is a normal outcome, not a loop error: %v", err)
	}
	if llmMock.callIdx != 1 {
		t.Fatalf("model calls = %d, want 1: a denial on who is asking cannot be fixed by asking the model again", llmMock.callIdx)
	}
	if bash.calls != 0 {
		t.Fatalf("the denied tool ran %d times", bash.calls)
	}
	denied := 0
	for _, m := range sess.Messages() {
		if m.Role == "tool" {
			denied++
		}
	}
	if denied != 1 {
		t.Fatalf("tool results = %d, want exactly one denial", denied)
	}
	if !strings.Contains(reply, "bash") || !strings.Contains(reply, "operator") {
		t.Fatalf("the reply must name the tool and the authority it needs; got %q", reply)
	}
	var stop *observerEvent
	for _, e := range obs.snapshot() {
		if e.eventType == policyStopEvent {
			e := e
			stop = &e
		}
	}
	if stop == nil {
		t.Fatalf("the turn trail must record that the denial ended the tool path")
	}
	if stop.details["rule"] != "operator_only" || stop.details["loop_stopped"] != true {
		t.Fatalf("the stop event must carry the rule and loop_stopped=true; got %v", stop.details)
	}
}

// A denial that judges the arguments must NOT end the turn: a corrected call can pass it, and the
// model needs the chance to send one. Here path_protection refuses a traversal, the model corrects
// the call, and the corrected call runs.
func TestLoop_ArgumentPolicyDenialLetsTheModelCorrectTheCall(t *testing.T) {
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	call := func(id, args string) *llm.Response {
		return &llm.Response{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{
			ID: id, Type: "function", Function: llm.ToolCallFunc{Name: "bash", Arguments: args},
		}}}
	}
	llmMock := &mockCompleter{responses: []*llm.Response{
		call("call-1", `{"command":"cat x","path":"../../etc/passwd"}`),
		call("call-2", `{"command":"echo hi"}`),
	}}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     llmMock,
		Tools:   reg,
		Policy:  policy.NewEngine(policy.DefaultConfig()),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-operator-path", "agent-1", "TestBot")
	sess.Authority = core.AuthorityOperator
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("run a command for me")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-operator-path"), obs)

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if llmMock.callIdx != 2 {
		t.Fatalf("model calls = %d, want 2: the model must get the chance to correct an argument denial", llmMock.callIdx)
	}
	if bash.calls != 1 {
		t.Fatalf("corrected call ran %d times, want 1", bash.calls)
	}
	denied := 0
	for _, e := range obs.snapshot() {
		if e.eventType == "tool_call_finished" && e.details["status"] == "denied" {
			denied++
		}
	}
	if denied != 1 {
		t.Fatalf("denied calls = %d, want 1: the first call must be the path_protection denial", denied)
	}
	if obs.sawEvent(policyStopEvent) {
		t.Fatal("an argument denial must not end the tool path")
	}
}
