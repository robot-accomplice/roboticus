package agent

import (
	"testing"

	"roboticus/internal/llm"
)

// The per-turn dynamic grounding tail (Local time, proof obligations, capability snapshot)
// MUST be its OWN system message AFTER the tool catalog — never concatenated into the system
// prompt. If it rides inside msg[0], a Local-time tick diverges msg[0] every turn and caps the
// llama.cpp prefix cache mid-message (Duncan+Neufreund recorded-state RCA: cache capped at the
// Local-time offset inside msg[0]). This test encodes the WHY: msg[0] must stay BYTE-IDENTICAL
// across turns when only the dynamic tail changes, and the tail must land past the tool catalog.
func TestDynamicGroundingTail_KeepsSystemPromptByteStable(t *testing.T) {
	const stableSystem = "<<<TRUST_BOUNDARY:abc123>>>STABLE FRAMEWORK PROMPT<<<TRUST_BOUNDARY:abc123>>>"
	const catalog = "Tool catalog (call request_tools to load):\n- calendar_read — read calendar events"

	build := func(tail string) *llm.Request {
		cb := NewContextBuilder(DefaultContextConfig())
		cb.SetSystemPrompt(stableSystem)
		cb.SetToolCatalog(catalog)
		cb.SetDynamicGroundingTail(tail)
		// Each call is one independent build; the prompt ledger (which extends a session's previous
		// request) is tested in context_prefix_ledger_test.go.
		forgetPromptLedger("dyn-ground-sess")
		sess := NewSession("dyn-ground-sess", "agent-1", "TestBot")
		sess.AddUserMessage("what time is it?")
		return cb.BuildRequest(sess)
	}

	req1 := build("## Runtime\n- Local time: 2026-07-02 14:32:01")
	req2 := build("## Runtime\n- Local time: 2026-07-02 14:32:17") // 16s later — the real cross-turn case

	// msg[0] is the system prompt and must be byte-identical across the two turns.
	if req1.Messages[0].Content != stableSystem {
		t.Fatalf("msg[0] should be exactly the stable system prompt (no tail concatenated); got:\n%q", req1.Messages[0].Content)
	}
	if req1.Messages[0].Content != req2.Messages[0].Content {
		t.Errorf("msg[0] diverged across turns when only Local time changed — prefix cache would bust.\nturn1=%q\nturn2=%q", req1.Messages[0].Content, req2.Messages[0].Content)
	}

	// The dynamic grounding message exists, carries the tail, and sits AFTER the tool catalog.
	catalogIdx, groundingIdx := -1, -1
	for i, m := range req1.Messages {
		switch m.ContextKind {
		case llm.ContextKindToolCatalog:
			catalogIdx = i
		case llm.ContextKindDynamicGrounding:
			groundingIdx = i
		}
	}
	if catalogIdx < 0 {
		t.Fatal("expected a tool_catalog message in the request")
	}
	if groundingIdx < 0 {
		t.Fatal("expected a dynamic_grounding message in the request")
	}
	if groundingIdx <= catalogIdx {
		t.Errorf("dynamic grounding (idx %d) must come AFTER the tool catalog (idx %d) so the static prefix stays contiguous", groundingIdx, catalogIdx)
	}
	if req1.Messages[groundingIdx].Content != "## Runtime\n- Local time: 2026-07-02 14:32:01" {
		t.Errorf("dynamic grounding message should carry the tail verbatim, got %q", req1.Messages[groundingIdx].Content)
	}

	// Empty tail => no dynamic_grounding message (shape unchanged for turns with no tail).
	reqEmpty := build("")
	for _, m := range reqEmpty.Messages {
		if m.ContextKind == llm.ContextKindDynamicGrounding {
			t.Error("empty tail must not produce a dynamic_grounding message")
		}
	}
}
