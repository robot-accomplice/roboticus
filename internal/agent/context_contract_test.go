package agent

import (
	"testing"

	"roboticus/internal/llm"
)

// The size rules and the content rules fail differently, which is why the content rules need their
// own check. An oversized request is rejected by the provider and is impossible to miss. A request
// that fits its budget but has lost the user's message is ACCEPTED and answered — the v1.0.6
// failure, where the agent replied that the user had not provided instructions.
func TestContextContract_FlagsAConversationWithNoCurrentUserMessage(t *testing.T) {
	msgs := []llm.Message{
		{Role: "system", Content: "rules", ContextKind: llm.ContextKindSystem},
		{Role: "assistant", Content: "earlier reply", ContextKind: llm.ContextKindHistory},
	}
	_, violations := enforceContextContract(msgs, nil)
	if !hasRule(violations, ruleCurrentUserPresent) {
		t.Fatalf("a request carrying conversation but no current_user message was not flagged: %+v", violations)
	}
}

func TestContextContract_CleanRequestReportsNothing(t *testing.T) {
	msgs := []llm.Message{
		{Role: "system", Content: "rules", ContextKind: llm.ContextKindSystem},
		{Role: "user", Content: "do the thing", ContextKind: llm.ContextKindCurrentUser},
	}
	if _, violations := enforceContextContract(msgs, nil); len(violations) != 0 {
		t.Fatalf("a well-formed request produced violations: %+v", violations)
	}
}

// An orphaned tool result is rejected outright by OpenAI-shaped providers, so it is the one fault
// the contract repairs rather than only reporting. Trimming must never be able to turn a long
// request into an invalid one.
func TestContextContract_RepairsOrphanedToolPairing(t *testing.T) {
	msgs := []llm.Message{
		{Role: "system", Content: "rules", ContextKind: llm.ContextKindSystem},
		{Role: "user", Content: "check it", ContextKind: llm.ContextKindCurrentUser},
		// A tool result whose assistant call was trimmed away.
		{Role: "tool", ToolCallID: "orphan-1", Content: "result with no call"},
		// An assistant call whose result was trimmed away.
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "orphan-2"}}, Content: "reasoning survives"},
	}
	repaired, violations := enforceContextContract(msgs, nil)
	if !hasRule(violations, ruleToolCallsPaired) {
		t.Fatalf("orphaned pairing was not reported: %+v", violations)
	}
	for _, m := range repaired {
		if m.Role == "tool" && m.ToolCallID == "orphan-1" {
			t.Error("the orphaned tool result survived; the provider would reject this request")
		}
		for _, tc := range m.ToolCalls {
			if tc.ID == "orphan-2" {
				t.Error("the unanswered tool call survived; the provider would reject this request")
			}
		}
	}
	// The assistant's reasoning is not collateral: losing it erases a step from the turn's trail.
	if !messagesContain(repaired, "reasoning survives") {
		t.Error("repairing the pairing discarded the assistant's reasoning along with the call")
	}
}

// A transcript full of tool calls, served with no tools declared, reads to the model as
// capabilities it has lost, and it reports itself unable to continue.
func TestContextContract_FlagsToolCallsWithNoToolsDeclared(t *testing.T) {
	msgs := []llm.Message{
		{Role: "system", Content: "rules", ContextKind: llm.ContextKindSystem},
		{Role: "user", Content: "go", ContextKind: llm.ContextKindCurrentUser},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1"}}},
		{Role: "tool", ToolCallID: "c1", Content: "ok"},
	}
	_, violations := enforceContextContract(msgs, nil)
	if !hasRule(violations, ruleToolsDeclaredWhenUsed) {
		t.Fatalf("tool calls with no declared tools were not flagged: %+v", violations)
	}
}

func hasRule(violations []contextContractViolation, rule contextContractRule) bool {
	for _, v := range violations {
		if v.Rule == rule {
			return true
		}
	}
	return false
}
