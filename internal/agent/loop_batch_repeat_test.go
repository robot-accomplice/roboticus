package agent

import (
	"context"
	"testing"

	"roboticus/internal/llm"
)

// Recorded 2026-12-08 (turn cf9d12b2): the model's last call asked for list_mail_folders {} three
// times in ONE batch. The batch merges duplicates, but the repeat detector counted each copy, saw three
// identical calls in a row, and ended the turn before the model could answer. The user got raw tool
// output. Identical calls inside one batch are one request, not a loop.
func TestLoop_IdenticalCallsInOneBatchAreNotALoop(t *testing.T) {
	call := func(id string) llm.ToolCall {
		return llm.ToolCall{ID: id, Type: "function", Function: llm.ToolCallFunc{Name: "echo", Arguments: `{}`}}
	}
	mock := &mockCompleter{responses: []*llm.Response{
		{ToolCalls: []llm.ToolCall{call("a"), call("b"), call("c")}},
		{Content: "Here is what I found."},
		{Content: "Here is what I found."},
	}}
	loop := NewLoop(LoopConfig{MaxTurns: 10, IdleThreshold: 5, LoopWindow: 3}, LoopDeps{
		LLM: mock, Tools: NewToolRegistry(), Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("list my folders")

	got, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if loop.DoneReason() == "loop detected: repeated tool calls" {
		t.Fatal("one batch with three identical calls was treated as a repeat loop")
	}
	if got != "Here is what I found." {
		t.Errorf("reply = %q, want the model's own answer", got)
	}
}
