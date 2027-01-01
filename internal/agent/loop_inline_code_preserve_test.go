package agent

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func TestLoop_PreservesInlineCodeBlockEmittedWithToolCall(t *testing.T) {
	reg := agenttools.NewRegistry()
	reg.Register(&namedTestTool{name: "write_file", output: "wrote balanced.go"})

	codeWithToolCall := "```go\npackage main\n\nfunc Balanced(s string) string {\n\treturn \"true\"\n}\n```"
	completer := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Content: codeWithToolCall,
				ToolCalls: []llm.ToolCall{
					{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "write_file", Arguments: `{"path":"balanced.go","content":"package main"}`}},
				},
			},
			{
				Content: "Done — the function is written to `balanced.go` and the inline code block is above.",
			},
		},
	}

	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:     completer,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	sess := NewSession("sess-loop-inline-303", "agent-1", "TestBot")
	sess.AddUserMessage("Write a Go function `func Balanced(s string) string` in a single fenced Go code block.")

	got, err := loop.Run(context.Background(), sess)
	if err != nil {
		t.Fatalf("loop.Run error: %v", err)
	}
	if !strings.Contains(got, "func Balanced(s string) string") {
		t.Fatalf("loop reply lost inline code block:\n%s", got)
	}
}
