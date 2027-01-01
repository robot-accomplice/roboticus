package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestBuildToolsOffRequest_StripsToolInstructionsAndRecallStubs(t *testing.T) {
	ctxBuilder := NewContextBuilder(DefaultContextConfig())
	sysPrompt := "You are Roboticus.\n" + buildToolUseBlock(PromptConfig{
		ToolNames: []string{"read_file", "search_capabilities", "request_tools"},
	}) + "\nThe answer to this turn depends on current or external state. Check that state with a tool before you answer. If no available tool can check it, say so instead of answering from memory."

	ctxBuilder.SetSystemPrompt(sysPrompt)

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		Context: ctxBuilder,
	})
	sess := NewSession("sess-tools-off-299", "agent-1", "TestBot")
	sess.AddUserMessage("Summarize the database state.\n\nThe answer to this turn depends on current or external state. Check that state with a tool before you answer. If no available tool can check it, say so instead of answering from memory.")
	sess.AddAssistantMessage("", []llm.ToolCall{
		{ID: "call-1", Type: "function", Function: llm.ToolCallFunc{Name: "read_file", Arguments: `{"path":"README.md"}`}},
		{ID: "call-2", Type: "function", Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{"path":"."}`}},
	})
	sess.AddToolResult("call-1", "read_file", `[compacted tool result: 4200 chars] Call recall_memory with tool_call_id "call-1" to inspect the full output.`, false)
	sess.AddToolResult("call-2", "list_directory", "README.md\ngo.mod", false)

	req := loop.buildToolsOffRequest(context.Background(), sess, finalReplyInstruction, sess.BuildTOTOF(finalReplyInstruction))
	if len(req.Tools) != 0 {
		t.Fatalf("expected req.Tools to be empty, got %d", len(req.Tools))
	}

	var all strings.Builder
	for _, m := range req.Messages {
		all.WriteString(m.Content)
		all.WriteByte('\n')
	}
	joined := all.String()

	for _, forbidden := range []string{
		`"tool_call"`,
		"search_capabilities",
		"request_tools",
		"Call recall_memory",
		"Check that state with a tool",
	} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("tools-off request must not contain %q\nfull prompt:\n%s", forbidden, joined)
		}
	}

	for _, required := range []string{
		"Tools are disabled for this final reply.",
		"1 earlier tool result(s) were compacted and are not shown.",
		"If the observed results do not show that state, say so instead of answering from memory.",
		"README.md\ngo.mod",
	} {
		if !strings.Contains(joined, required) {
			t.Errorf("tools-off request missing %q\nfull prompt:\n%s", required, joined)
		}
	}
}

// TestBuildToolsOffRequest_SlowLocalRoutePreservesPrefixAndSetsToolChoiceNone verifies
// that local routes keep req.Tools, msg[0], and prior tool messages intact on tools-off
// calls so the local llama.cpp KV cache is not wiped by a mid-turn prefix rewrite.
func TestBuildToolsOffRequest_SlowLocalRoutePreservesPrefixAndSetsToolChoiceNone(t *testing.T) {
	ctxBuilder := NewContextBuilder(DefaultContextConfig())
	sysPrompt := "You are Roboticus.\n" + buildToolUseBlock(PromptConfig{
		ToolNames: []string{"read_file"},
	})
	ctxBuilder.SetSystemPrompt(sysPrompt)
	defs := []llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "read_file",
			Description: "Read a file",
			Parameters:  []byte(`{"type":"object"}`),
		},
	}}
	ctxBuilder.SetTools(defs)

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Context: ctxBuilder})
	sess := NewSession("sess-tools-off-local-kv", "agent-1", "TestBot")
	sess.SetSlowLocalRoute(true)
	sess.AddUserMessage("Read README.md")
	sess.AddAssistantMessage("", []llm.ToolCall{
		{ID: "call-1", Type: "function", Function: llm.ToolCallFunc{Name: "read_file", Arguments: `{"path":"README.md"}`}},
	})
	sess.AddToolResult("call-1", "read_file", "hello world", false)

	thinkReq := ctxBuilder.BuildRequest(sess)
	offReq := loop.buildToolsOffRequest(context.Background(), sess, finalReplyInstruction, sess.BuildTOTOF(finalReplyInstruction))

	if offReq.ToolChoice != llm.ToolChoiceNone {
		t.Fatalf("ToolChoice = %q, want %q", offReq.ToolChoice, llm.ToolChoiceNone)
	}
	if len(offReq.Tools) != len(thinkReq.Tools) {
		t.Fatalf("req.Tools len = %d, want %d (must stay intact for KV cache)", len(offReq.Tools), len(thinkReq.Tools))
	}
	if offReq.Messages[0].Content != thinkReq.Messages[0].Content {
		t.Fatalf("msg[0] mutated on slow local tools-off request; this wipes the KV cache")
	}
	hasToolMsg := false
	for _, m := range offReq.Messages {
		if m.Role == "tool" && m.ToolCallID == "call-1" {
			hasToolMsg = true
			break
		}
	}
	if !hasToolMsg {
		t.Fatalf("prior tool message collapsed on slow local tools-off request; this breaks append-only KV prefix")
	}
}
