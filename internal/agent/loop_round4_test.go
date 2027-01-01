package agent

import (
	"encoding/json"
	"testing"

	"roboticus/internal/llm"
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

func TestPromptLedger_ListenSlowLocalReusesToolsUntilHydrated(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-listen-slow-local")
	sess.Channel = "listen"
	sess.SetSlowLocalRoute(true)
	sess.SetTurnEnvelopePolicy("standard", "core", "question")

	toolA := llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: "request_tools", Parameters: json.RawMessage(`{}`)}}
	toolB := llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: "web_search", Parameters: json.RawMessage(`{}`)}}

	cb1 := ledgerBuilder("[Active Memory] A", "g1")
	cb1.SetTools([]llm.ToolDef{toolA})
	turn1 := []llm.Message{{Role: "user", Content: "Hello"}}
	req1 := cb1.buildRequestFromMessages(sess, turn1, nil)

	// Turn 2 speculative widening on listen must preserve Turn 1's tools to keep KV warm.
	cb2 := ledgerBuilder("[Active Memory] A", "g2")
	cb2.SetTools([]llm.ToolDef{toolA, toolB})
	turn2 := append(append([]llm.Message{}, turn1...),
		llm.Message{Role: "assistant", Content: "Hi"},
		llm.Message{Role: "user", Content: "What time is it in Geneva?"})
	req2 := cb2.buildRequestFromMessages(sess, turn2, nil)
	assertExtends(t, req1, req2)
	if len(req2.Tools) != 1 {
		t.Fatalf("listen follow-up should keep 1 tool to preserve KV cache, got %d", len(req2.Tools))
	}

	// After mid-turn request_tools runs, the hydrated tool must be installed.
	turn2Hydrated := append(append([]llm.Message{}, turn2...),
		llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "request_tools", Arguments: `{"tools":["web_search"]}`}}}},
		llm.Message{Role: "tool", ToolCallID: "c1", Name: "request_tools", Content: "hydrated web_search"})
	req3 := cb2.buildRequestFromMessages(sess, turn2Hydrated, nil)
	if len(req3.Tools) != 2 {
		t.Fatalf("post-hydration listen step must install hydrated tool, got %d tools", len(req3.Tools))
	}
}

func TestConstrainRequestToolsForDelegationPhase_SkipsReadOnlySurface(t *testing.T) {
	sess := NewSession("ro-delegation-skip", "agency", "Duncan")
	sess.SetReadOnlyToolSurface(true)
	sess.SetRequiredActionEvidence([]string{"delegation"})

	req := &llm.Request{
		Tools: []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}}},
	}
	directive, pinned, missing := constrainRequestToolsForDelegationPhase(sess, req, nil)
	if directive != "" || pinned || missing != "" {
		t.Fatalf("read-only surface must not force delegation; got directive=%q pinned=%v missing=%q", directive, pinned, missing)
	}
	if len(req.Tools) != 1 || req.Tools[0].Function.Name != "read_file" {
		t.Fatalf("read-only surface must not mutate req.Tools; got %+v", req.Tools)
	}
}
