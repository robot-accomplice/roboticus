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
	// Two calls: the denied tool call, then the tool-free call that writes the reply. The second
	// scripted response asks for bash again; it must not run (bash.calls below) and must not loop.
	if llmMock.callIdx != 2 {
		t.Fatalf("model calls = %d, want 2: a denial on who is asking cannot be fixed by retrying, only explained", llmMock.callIdx)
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

// A denial that ends the tool path must not end the turn with the framework's sentence as the
// reply. Recorded on the 35B bars task (2026-12-07, turn 4dbd668a): after three fetches and a page
// read, browser_click was denied on authority, the loop stopped, and the whole reply was "I did not
// run browser_click: dangerous tools require self-generated or higher authority." The evidence the
// turn had gathered never reached the user. Framework text never replaces the model's reply.
//
// The rule held here: after such a denial the model is called once more WITHOUT tools, told which
// call was refused and why, and its text is the reply. The denied tool still never runs, and the
// model cannot call a tool again in this turn (KOP-394).
func TestLoop_PathEndingDenialLetsTheModelWriteTheReply(t *testing.T) {
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	askBash := &llm.Response{Model: "m", Provider: "p", ToolCalls: []llm.ToolCall{{
		ID: "call-1", Type: "function", Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"echo hi"}`},
	}}}
	const written = "I can't run commands from this channel; that needs operator authority."
	retry := &llm.Response{Model: "m", Provider: "p", Content: written, ToolCalls: []llm.ToolCall{{
		ID: "call-2", Type: "function", Function: llm.ToolCallFunc{Name: "bash", Arguments: `{"command":"echo hi"}`},
	}}}
	mock := &requestCapturingCompleter{responses: []*llm.Response{askBash, retry}}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM: mock, Tools: reg, Policy: policy.NewEngine(policy.DefaultConfig()), Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-peer-denied-reply", "agent-1", "TestBot")
	sess.Authority = core.AuthorityPeer
	sess.SecurityClaim = &core.SecurityClaim{Authority: core.AuthorityPeer, SenderID: "U0PEER", Channel: "slack"}
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	sess.AddUserMessage("run a command for me")
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-peer-denied-reply"), &recordingObserver{})

	reply, err := loop.Run(ctx, sess)
	if err != nil {
		t.Fatalf("a policy denial is a normal outcome, not a loop error: %v", err)
	}
	if len(mock.requests) != 2 {
		t.Fatalf("model calls = %d, want 2: the tool call, then one call that writes the reply", len(mock.requests))
	}
	final := mock.requests[1]
	if len(final.Tools) != 0 {
		t.Fatalf("the reply call offered %d tools; after a path-ending denial the model must not call a tool again", len(final.Tools))
	}
	if !messagesContain(final.Messages, "bash") || !messagesContain(final.Messages, "operator") {
		t.Fatalf("the reply call must tell the model which call was refused and why")
	}
	if bash.calls != 0 {
		t.Fatalf("the denied tool ran %d times", bash.calls)
	}
	if reply != written {
		t.Fatalf("the reply must be the model's own text; got %q", reply)
	}
	if sess.AnswerFrameworkAuthored() {
		t.Fatalf("the model wrote this reply; it must not be marked framework-authored")
	}
}
