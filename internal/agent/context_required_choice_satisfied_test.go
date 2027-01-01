package agent

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// recordedRecallMemoryOutput is the exact recall_memory result from the vince bench turn
// c24fc38c738fac6f3a24f232eb4b0b1e (2026-11-18), trimmed to its first entry.
const recordedRecallMemoryOutput = `recall_memory found 4 stored value(s) for "deployment project":
1. Goal: Search your memories for anything about the deployment project. | Outcome: success | Actions: recall_memory → recall_memory (recall id: 495e25942b1e21f94d8f8b6d42113444)`

// A required-evidence obligation forces tool_choice=required so a weak model calls the tool
// instead of narrating. Once a tool of that class has returned a usable result, the obligation is
// met: the next inference must be free to answer. Forcing required again leaves the model no legal
// final answer, and a provider that honours "required" fails the turn with "ignored
// tool_choice=required". Recorded on vince: recall_memory succeeded, the multi_step_followup was
// sent with tool_choice=required, and the turn failed as forced_tool_choice_unsupported.
func TestBuildRequest_RequiredEvidenceReleasedOnceProofIsPresent(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 4000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("system")
	cb.SetTools([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
	})

	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("Search your memories for anything about the deployment project. What can you find?")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationMemoryRead)})

	if got := cb.BuildRequest(sess).ToolChoice; got != llm.ToolChoiceRequired {
		t.Fatalf("opening ToolChoice = %q, want %q: the obligation is unmet", got, llm.ToolChoiceRequired)
	}

	sess.AddAssistantMessage("", []llm.ToolCall{{ID: "c1", Type: "function",
		Function: llm.ToolCallFunc{Name: "recall_memory", Arguments: `{"query": "deployment project"}`}}})
	sess.AddToolResult("c1", "recall_memory", recordedRecallMemoryOutput, false)

	if got := cb.BuildRequest(sess).ToolChoice; got == llm.ToolChoiceRequired {
		t.Fatalf("follow-up ToolChoice = %q after recall_memory succeeded; the obligation is met, so the model must be free to answer", got)
	}
}

// A failed tool of the required class is not proof. The obligation stays, so the model is still
// forced to act (retry or another tool of the class) rather than narrate around the failure.
func TestBuildRequest_RequiredEvidenceHeldWhenToolFailed(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 4000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("system")
	cb.SetTools([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("Search your memories for anything about the deployment project.")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationMemoryRead)})
	sess.AddAssistantMessage("", []llm.ToolCall{{ID: "c1", Type: "function",
		Function: llm.ToolCallFunc{Name: "recall_memory", Arguments: `{"query": "deployment project"}`}}})
	sess.AddToolResult("c1", "recall_memory", "Error: memory store unavailable", true)

	if got := cb.BuildRequest(sess).ToolChoice; got != llm.ToolChoiceRequired {
		t.Fatalf("ToolChoice = %q after a failed recall_memory, want %q: no proof yet", got, llm.ToolChoiceRequired)
	}
}
