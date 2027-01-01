// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func recallCall(id, args string) *llm.Response {
	return &llm.Response{Model: "kimi-k2-turbo-preview", Provider: "moonshot", ToolCalls: []llm.ToolCall{{
		ID: id, Type: "function", Function: llm.ToolCallFunc{Name: "recall_memory", Arguments: args},
	}}}
}

func churnLoop(t *testing.T, responses []*llm.Response) (*Loop, *readOnlySearchTool, *requestCapturingCompleter) {
	t.Helper()
	mock := &requestCapturingCompleter{responses: responses}
	reg := NewToolRegistry()
	tool := &readOnlySearchTool{}
	reg.Register(tool)
	cfg := DefaultLoopConfig()
	cfg.MaxReadOnlyExploration = 2
	loop := NewLoop(cfg, LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: &recordingToolCallRecorder{},
		Context:  NewContextBuilder(DefaultContextConfig()),
	})
	return loop, tool, mock
}

func churnSession() *Session {
	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("create the deployment workflow file")
	session.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	return session
}

// The churn guard used to end the turn and write its own reply: "I stopped because this direct
// execution turn kept gathering context without taking action...". That text reached Telegram as
// A live agent's answer (turn 5b014470, 2026-12-05) to "Redraft it and send it ASAP". Framework text must
// never stand in for the model's reply. The guard now stops the exploration and makes the MODEL
// answer: the blocked call returns "not run", and a second blocked call sends the turn to reflect,
// where tools are off and the model writes the reply.
func TestLoop_ReadOnlyChurnMakesTheModelAnswer(t *testing.T) {
	answer := "I have the draft from earlier; I will send it once you confirm the recipient."
	loop, tool, mock := churnLoop(t, []*llm.Response{
		recallCall("call-1", `{"query":"deploy workflow"}`),
		recallCall("call-2", `{"query":"deploy rollback"}`),
		recallCall("call-3", `{"query":"deploy canary"}`), // stop 1: not run, tools stay live
		recallCall("call-4", `{"query":"deploy notes"}`),  // stop 2: reflect, tools off
		{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: answer},
	})
	session := churnSession()
	obs := &recordingObserver{}

	result, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != answer {
		t.Fatalf("result = %q, want the model's own reply %q", result, answer)
	}
	if tool.calls != 2 {
		t.Fatalf("tool ran %d times, want 2: calls past the threshold must not run", tool.calls)
	}
	if len(mock.requests) != 5 || len(mock.requests[4].Tools) != 0 {
		t.Fatalf("want 5 model calls with the last one tool-free (reflect); got %d", len(mock.requests))
	}
	stops := 0
	for _, ev := range obs.events {
		switch ev.eventType {
		case "read_only_exploration_stopped":
			stops++
			if got := ev.details["stop"]; got != stops {
				t.Fatalf("stop = %v, want %d", got, stops)
			}
		case "loop_terminated":
			t.Fatalf("the turn was terminated, but the model answered: %+v", ev.details)
		}
	}
	if stops != 2 {
		t.Fatalf("read_only_exploration_stopped events = %d, want 2", stops)
	}
	if got := obs.summary["primary_diagnosis"]; got != "exploratory_tool_churn" {
		t.Fatalf("primary_diagnosis = %v, want exploratory_tool_churn", got)
	}
	for _, msg := range session.Messages() {
		if msg.Role == "assistant" && strings.Contains(msg.Content, "gathering context") {
			t.Fatalf("framework text reached the transcript as an assistant message: %q", msg.Content)
		}
	}
}

// When the model keeps exploring even after reflect, the turn ends. It still ships nothing the
// framework wrote: mid-loop narration attached to a tool call is not treated as the final answer
// (KOP-488), so finalizeContent issues a final tools-off request and returns that model reply.
func TestLoop_ReadOnlyChurnAfterReflectEndsWithTheModelsText(t *testing.T) {
	narration := "The draft is ready; checking the sent folder first."
	finalReply := "Here is the final answer without further tool calls."
	reflect := recallCall("call-5", `{"query":"deploy canary token=abcdefghijklmnop1234"}`)
	reflect.Content = narration
	loop, tool, _ := churnLoop(t, []*llm.Response{
		recallCall("call-1", `{"query":"a"}`),
		recallCall("call-2", `{"query":"b"}`),
		recallCall("call-3", `{"query":"c"}`),
		recallCall("call-4", `{"query":"d"}`),
		reflect, // stop 3: terminate
		{Content: finalReply},
	})
	session := churnSession()
	obs := &recordingObserver{}

	result, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != finalReply+"\n\nFiles changed: none" {
		t.Fatalf("result = %q, want final tools-off reply %q with engine file-change status line (not mid-loop tool-call narration)", result, finalReply)
	}
	if got := loop.DoneReason(); got != "loop terminated: exploratory read-only tool churn" {
		t.Fatalf("done reason = %q", got)
	}
	if tool.calls != 2 {
		t.Fatalf("tool ran %d times, want 2", tool.calls)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType != "loop_terminated" {
			continue
		}
		found = true
		if got := ev.details["reason_code"]; got != "exploratory_tool_churn" {
			t.Fatalf("reason_code = %v", got)
		}
		// The blocked call never runs, so the tool_calls ledger never sees it. This event is the
		// only record of what the model asked for.
		if got := ev.details["tool_call_id"]; got != "call-5" {
			t.Fatalf("tool_call_id = %v, want call-5 (the blocked call)", got)
		}
		// Secrets are scrubbed: the event lands in the observability store.
		if got := ev.details["tool_arguments"]; got != `{"query":"deploy canary token=[REDACTED:secret_kv]"}` {
			t.Fatalf("tool_arguments = %v", got)
		}
	}
	if !found {
		t.Fatal("expected loop_terminated event")
	}
}

func TestReadOnlyHardCap_AllowsRequestToolsHydratingActionTool(t *testing.T) {
	loop := &Loop{
		config: LoopConfig{
			MaxReadOnlyExploration: 3,
			ReadOnlyHardCap:        6,
		},
		totalReadOnlyCalls: 6,
	}
	sess := NewSession("s-hardcap", "a", "n")
	sess.AddUserMessage("run the diagnostics script")

	// At hard cap (6), requesting a non-read-only action tool (bash) must pass through.
	actionHydrate := llm.ToolCall{
		ID:   "tc-bash",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "request_tools",
			Arguments: `{"names":["bash"]}`,
		},
	}
	if trig := loop.readOnlyExplorationTrigger(sess, actionHydrate); trig.fired {
		t.Fatalf("request_tools hydrating bash was unexpectedly blocked by %s", trig.guard)
	}

	// At hard cap (6), requesting only another read-only tool must still be blocked.
	readOnlyHydrate := llm.ToolCall{
		ID:   "tc-read",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "request_tools",
			Arguments: `{"names":["read_file"]}`,
		},
	}
	if trig := loop.readOnlyExplorationTrigger(sess, readOnlyHydrate); !trig.fired || trig.guard != "read_only_hard_cap" {
		t.Fatalf("request_tools hydrating read_file at hard cap: got fired=%v guard=%q, want read_only_hard_cap", trig.fired, trig.guard)
	}
}
