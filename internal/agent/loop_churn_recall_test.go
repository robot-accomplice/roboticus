package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type sizedReadTool struct {
	name   string
	output string
	calls  int
}

func (t *sizedReadTool) Name() string               { return t.name }
func (t *sizedReadTool) Description() string        { return t.name }
func (t *sizedReadTool) Risk() agenttools.RiskLevel { return agenttools.RiskSafe }
func (t *sizedReadTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t *sizedReadTool) Execute(_ context.Context, _ string, _ *agenttools.Context) (*agenttools.Result, error) {
	t.calls++
	return &agenttools.Result{Output: t.output, Source: "builtin"}, nil
}

func toolCallResponse(id, name, args string) *llm.Response {
	return &llm.Response{Model: "gemma-4-12b-it-q4", Provider: "local-chat", ToolCalls: []llm.ToolCall{{
		ID: id, Type: "function", Function: llm.ToolCallFunc{Name: name, Arguments: args},
	}}}
}

// Replays loyd turn 52cb55a5 (2026-11-26, main-779f5e99, gemma-4-12b-it-q4, 16384-token window).
// The operator asked for four read-only steps and a summary. The tool outputs had the recorded sizes
// (tool_calls.output: 208, 54380, 317, 3593 bytes). read_inbox cannot fit the window, so the request
// builder cut it and told the model to "Call recall_memory with tool_call_id" to fetch the rest. The
// model did exactly that, and the read-only churn guard counted the framework's own invitation as the
// fifth exploratory step and ended the turn with a canned message instead of the summary.
//
// A recall of an output that the framework withheld in this turn is not exploration: it reads back
// evidence the turn already gathered. Counting it as churn makes the context shaper and the guard
// contradict each other, so the turn fails exactly when the shaper did its job.
func TestLoop_RecallOfWithheldEvidenceIsNotExploratoryChurn(t *testing.T) {
	reg := NewToolRegistry()
	recall := &sizedReadTool{name: "recall_memory", output: "From: ops@example.test Subject: quarterly numbers"}
	for _, tool := range []*sizedReadTool{
		{name: "list_mail_folders", output: strings.Repeat("f", 208)},
		{name: "read_inbox", output: "From: ops@example.test Subject: quarterly numbers\n" + strings.Repeat("m", 54380)},
		{name: "get_channel_health", output: strings.Repeat("h", 317)},
		{name: "slack_list_channels", output: strings.Repeat("c", 3593)},
		recall,
	} {
		reg.Register(tool)
	}
	const summary = "Folders: 1. Inbox: quarterly numbers. Slack: healthy."
	mock := &requestCapturingCompleter{responses: []*llm.Response{
		toolCallResponse("call-folders", "list_mail_folders", `{}`),
		toolCallResponse("call-inbox", "read_inbox", `{"days":10,"limit":25}`),
		toolCallResponse("call-health", "get_channel_health", `{}`),
		toolCallResponse("call-slack", "slack_list_channels", `{"limit":50}`),
		toolCallResponse("call-recall", "recall_memory", `{"tool_call_id":"call-inbox"}`),
		{Model: "gemma-4-12b-it-q4", Provider: "local-chat", Content: summary},
	}}
	ctxCfg := DefaultContextConfig()
	ctxCfg.ModelContextWindow = 16384
	cfg := DefaultLoopConfig() // MaxReadOnlyExploration: 4, as on loyd
	// The recorded turn predates the per-result admission bound (KOP-174/177). With the bound on,
	// the 54380-byte read_inbox result is cut as it is admitted, so it never reaches the assembler
	// and the assembler never elides it, which removes the recall invitation this test is about.
	// Disabling the bound is how the replay keeps the ASSEMBLY path under test. The two defences
	// are independent: the bound stops one oversized result, the assembler stops an oversized
	// request, and only the second one asks the model to call recall_memory.
	cfg.ToolResultContextTokens = -1
	loop := NewLoop(cfg, LoopDeps{LLM: mock, Tools: reg, Context: NewContextBuilder(ctxCfg)})

	session := NewSession("ea-replay", "agent-1", "TestBot")
	session.AddUserMessage("Read-only check, do not send, move or archive anything. Step 1: list my mail folders. " +
		"Step 2: read my inbox. Step 3: check channel health. Step 4: list Slack channels. " +
		"Then give me a three-line summary of what you found.")
	session.SetTaskVerificationHints("task", "simple", "execute_directly", nil)
	obs := &recordingObserver{}

	result, err := loop.Run(llm.WithInferenceObserver(context.Background(), obs), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Precondition: the framework itself invited the recall. Without this the test would prove nothing
	// about the contradiction, only that a fifth read-only call trips the guard.
	if len(mock.requests) < 5 {
		t.Fatalf("model called %d times, want at least 5", len(mock.requests))
	}
	if !messagesContain(mock.requests[4].Messages, `Call recall_memory with tool_call_id "call-inbox"`) {
		t.Fatal("call 5's request did not invite a recall of call-inbox; the replay no longer matches the recorded turn")
	}

	for _, ev := range obs.events {
		if ev.eventType == "loop_terminated" && ev.details["reason_code"] == "exploratory_tool_churn" {
			t.Fatalf("the guard ended the turn on the recall the framework asked for: %+v", ev.details)
		}
	}
	if recall.calls != 1 {
		t.Errorf("recall_memory executed %d times, want 1", recall.calls)
	}
	if result != summary {
		t.Errorf("result = %q, want the model's summary", result)
	}
}

// The exemption covers only a read-back of evidence this session holds. Anything wider turns the churn
// guard off for recall_memory: a query recall explores, and an id the session never produced is a
// guess, not a read-back.
func TestRecallsGatheredEvidence_OnlyReadBacksOfHeldResults(t *testing.T) {
	session := NewSession("s", "agent-1", "TestBot")
	session.AddUserMessage("read my inbox")
	session.AddAssistantMessage("", []llm.ToolCall{{ID: "call-inbox", Function: llm.ToolCallFunc{Name: "read_inbox", Arguments: `{}`}}})
	session.AddToolResult("call-inbox", "read_inbox", "mail", false)

	call := func(id, name, args string) llm.ToolCall {
		return llm.ToolCall{ID: id, Function: llm.ToolCallFunc{Name: name, Arguments: args}}
	}
	for _, c := range []struct {
		name string
		tc   llm.ToolCall
		want bool
	}{
		{"read-back of a held result", call("call-r", "recall_memory", `{"tool_call_id":"call-inbox"}`), true},
		{"id the session never produced", call("call-r", "recall_memory", `{"tool_call_id":"call-guess"}`), false},
		{"id naming the recall itself", call("call-r", "recall_memory", `{"tool_call_id":"call-r"}`), false},
		{"query recall explores", call("call-r", "recall_memory", `{"query":"inbox"}`), false},
		{"another tool with the same argument", call("call-r", "search_memory", `{"tool_call_id":"call-inbox"}`), false},
		{"malformed arguments", call("call-r", "recall_memory", `{"tool_call_id":`), false},
	} {
		if got := recallsGatheredEvidence(session, c.tc); got != c.want {
			t.Errorf("%s: recallsGatheredEvidence = %v, want %v", c.name, got, c.want)
		}
	}
}
