package session

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestAssistantContentForCurrentTurn_PreservesInlineCodeBlockFromToolCallMessage(t *testing.T) {
	s := New("sess-inline-code-303", "agent-1", "TestBot")
	s.AddUserMessage("Write a Go function `func Balanced(s string) string` in a single fenced Go code block.")

	codeMsg := "Here is the implementation:\n\n```go\npackage main\n\nfunc Balanced(s string) string {\n\treturn \"true\"\n}\n```"
	s.AddAssistantMessage(codeMsg, []llm.ToolCall{
		{ID: "call-1", Type: "function", Function: llm.ToolCallFunc{Name: "write_file", Arguments: `{"path":"balanced.go","content":"..."}`}},
	})
	s.AddToolResult("call-1", "write_file", "wrote balanced.go", false)
	s.AddAssistantMessage("Done — the function is written to `balanced.go` and the inline code block is above.", nil)

	got := s.AssistantContentForCurrentTurn()
	if !strings.Contains(got, "func Balanced(s string) string") {
		t.Fatalf("delivered reply lost inline code block from tool-call message:\n%s", got)
	}
	if !strings.Contains(got, "Done — the function is written") {
		t.Fatalf("delivered reply lost final confirmation prose:\n%s", got)
	}
	if strings.Contains(got, "Here is the implementation:") {
		t.Fatalf("delivered reply must not copy planning prose outside the code block:\n%s", got)
	}
}

func TestAssistantContentForCurrentTurn_DoesNotDeliverPlanningProseOrToolCallJSON(t *testing.T) {
	t.Run("planning prose only is not copied", func(t *testing.T) {
		s := New("sess-plan-only-303", "agent-1", "TestBot")
		s.AddUserMessage("Check the workspace.")
		s.AddAssistantMessage("I'll inspect the workspace first.", []llm.ToolCall{
			{ID: "call-1", Type: "function", Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{"path":"."}`}},
		})
		s.AddToolResult("call-1", "list_directory", "README.md", false)
		s.AddAssistantMessage("The workspace contains README.md.", nil)

		got := s.AssistantContentForCurrentTurn()
		if got != "The workspace contains README.md." {
			t.Fatalf("got %q, want only final answer", got)
		}
	})

	t.Run("tool_call JSON fence is not copied", func(t *testing.T) {
		s := New("sess-tooljson-303", "agent-1", "TestBot")
		s.AddUserMessage("Check the workspace.")
		s.AddAssistantMessage("```json\n{\"tool_call\": {\"name\": \"list_directory\"}}\n```", []llm.ToolCall{
			{ID: "call-1", Type: "function", Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{"path":"."}`}},
		})
		s.AddToolResult("call-1", "list_directory", "README.md", false)
		s.AddAssistantMessage("The workspace contains README.md.", nil)

		got := s.AssistantContentForCurrentTurn()
		if strings.Contains(got, "tool_call") {
			t.Fatalf("must not copy tool_call JSON fence into delivered reply: %q", got)
		}
	})
}
