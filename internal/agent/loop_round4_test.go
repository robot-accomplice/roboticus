package agent

import (
	"encoding/json"
	"testing"

	"kopos/internal/llm"
)

func TestDiscoveryToolsDoNotIncrementExplorationStreak(t *testing.T) {
	l := &Loop{config: LoopConfig{MaxReadOnlyExploration: 2}}
	sess := NewSession("s-disc", "a1", "Test")
	for _, name := range []string{"get_tool_list", "search_capabilities", "request_tools", "list-available-skills"} {
		l.noteToolOutcome(sess, llm.ToolCall{Function: llm.ToolCallFunc{Name: name}}, name, nil)
	}
	if l.readOnlyExplorationStreak != 0 {
		t.Fatalf("discovery calls must not increment readOnlyExplorationStreak, got %d", l.readOnlyExplorationStreak)
	}
	if l.totalReadOnlyCalls != 4 {
		t.Fatalf("discovery calls must still count toward totalReadOnlyCalls hard cap, got %d", l.totalReadOnlyCalls)
	}
}

func TestBuildToolContext_FallsBackToDefaultAgentID(t *testing.T) {
	l := &Loop{config: LoopConfig{DefaultAgentID: "duncan"}}
	sess := NewSession("s-empty-agent", "", "Duncan")
	tctx := l.buildToolContext(sess)
	if tctx.AgentID != "duncan" {
		t.Fatalf("expected fallback AgentID %q, got %q", "duncan", tctx.AgentID)
	}
}

func TestPromptLedger_LightFollowUpReusesTurn1Tools(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-light-followup")
	sess.SetTurnEnvelopePolicy("light", "core", "conversational")

	toolA := llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: "request_tools", Parameters: json.RawMessage(`{}`)}}
	toolB := llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: "get_memory_stats", Parameters: json.RawMessage(`{}`)}}

	cb1 := ledgerBuilder("[Active Memory] A", "g1")
	cb1.SetTools([]llm.ToolDef{toolA})
	turn1 := []llm.Message{{Role: "user", Content: "Reply with OK only."}}
	req1 := cb1.buildRequestFromMessages(sess, turn1, nil)

	cb2 := ledgerBuilder("[Active Memory] A", "g2")
	cb2.SetTools([]llm.ToolDef{toolA, toolB}) // speculative Turn-2 expansion
	turn2 := append(append([]llm.Message{}, turn1...),
		llm.Message{Role: "assistant", Content: "OK"},
		llm.Message{Role: "user", Content: "Reply with OK2 only."})
	req2 := cb2.buildRequestFromMessages(sess, turn2, nil)

	assertExtends(t, req1, req2)
	if len(req2.Tools) != 1 || req2.Tools[0].Function.Name != "request_tools" {
		t.Fatalf("light follow-up must reuse Turn 1 tool surface to preserve KV cache, got %d tools", len(req2.Tools))
	}
}
