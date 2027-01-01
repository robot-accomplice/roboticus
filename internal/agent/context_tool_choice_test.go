package agent

import (
	"testing"

	"roboticus/internal/llm"
)

func TestRequiredToolChoice_ConversationGreetingSetsToolChoiceNone(t *testing.T) {
	sess := NewSession("sess-greeting-no-tools", "agent-1", "Duncan")
	sess.SetNoToolsForTurn(true)
	tools := []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "request_tools"}}}

	if got := requiredToolChoice(sess, tools); got != llm.ToolChoiceNone {
		t.Fatalf("requiredToolChoice = %q, want %q", got, llm.ToolChoiceNone)
	}

	// Clearing the flag on the next turn restores default auto tool choice.
	sess.SetNoToolsForTurn(false)
	if got := requiredToolChoice(sess, tools); got != "" {
		t.Fatalf("requiredToolChoice after reset = %q, want empty (auto)", got)
	}
}
