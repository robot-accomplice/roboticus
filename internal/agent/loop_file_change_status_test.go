package agent

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// #365: A turn that ends early with no file change and a false model reply
// ("Done. Written.") must append the engine-authored "Files changed: none" line.
func TestFinalizeContent_EarlyTerminationAppendsFilesChangedNone_365(t *testing.T) {
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Model:        "glm-4.7-flash",
				Provider:     "bundled-llama.cpp",
				Content:      "Done. Written.",
				FinishReason: llm.FinishReasonStop,
			},
		},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     mock,
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-early-365", "agent-1", "Bot")
	sess.AddUserMessage("Jot this down in ./ideas.md: solar powered kettle")
	loop.terminate("loop detected: repeated tool calls")

	got := loop.finalizeContent(context.Background(), sess)
	if !strings.Contains(got, "Done. Written.") {
		t.Fatalf("expected model reply preserved, got %q", got)
	}
	if !strings.Contains(got, "Files changed: none") {
		t.Fatalf("expected engine-authored status line 'Files changed: none', got %q", got)
	}
}

// #365: A turn that changed ./b.txt must include ./b.txt in the status line.
func TestFinalizeContent_ChangedFileAppendsPathInStatusLine_365(t *testing.T) {
	ws := t.TempDir()
	reg := NewToolRegistry()
	reg.Register(&agenttools.WriteFileTool{})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Model:        "glm-4.7-flash",
				Provider:     "bundled-llama.cpp",
				FinishReason: llm.FinishReasonToolCalls,
				ToolCalls: []llm.ToolCall{{
					ID:   "call-w1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "write_file",
						Arguments: `{"path":"./b.txt","content":"summary text"}`,
					},
				}},
			},
			{
				Model:        "glm-4.7-flash",
				Provider:     "bundled-llama.cpp",
				Content:      "Summary saved.",
				FinishReason: llm.FinishReasonStop,
			},
		},
	}
	cfg := DefaultLoopConfig()
	cfg.TurnBackupRoot = t.TempDir()
	loop := NewLoop(cfg, LoopDeps{
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-wrote-365", "agent-1", "Bot")
	sess.Workspace = ws
	sess.AddUserMessage("Write the summary to ./b.txt")

	got, err := loop.Run(context.Background(), sess)
	if err != nil {
		t.Fatalf("loop.Run: %v", err)
	}
	if !strings.Contains(got, "Files changed: ./b.txt") {
		t.Fatalf("expected status line naming ./b.txt, got %q", got)
	}
}

// #365: A normal conversation turn with no file changes, no write obligation,
// no write attempt, and no early termination must NOT append a status line.
func TestFinalizeContent_NormalConversationHasNoStatusLine_365(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     &requestCapturingCompleter{},
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-chat-365", "agent-1", "Bot")
	sess.AddUserMessage("Hello, how are you?")
	sess.AddAssistantMessage("I am doing well, thanks for asking.", nil)

	got := loop.finalizeContent(context.Background(), sess)
	if got != "I am doing well, thanks for asking." {
		t.Fatalf("normal conversation should have no status line, got %q", got)
	}
}
