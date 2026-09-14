package llm

import "testing"

// TestConsolidateSystemMessages_StrictTemplateShape reproduces the captured Ministral failure shape
// (system,system,user,system,system) and proves it collapses to a single leading system + the user,
// which strict Mistral templates accept. Tool-call/tool messages must pass through untouched.
func TestConsolidateSystemMessages_StrictTemplateShape(t *testing.T) {
	in := []map[string]any{
		{"role": "system", "content": "A"},
		{"role": "system", "content": "B"},
		{"role": "user", "content": "hi"},
		{"role": "system", "content": "C"},
		{"role": "system", "content": "D"},
	}
	out := consolidateSystemMessages(in)
	if len(out) != 2 {
		t.Fatalf("want 2 messages (1 system + user), got %d: %+v", len(out), out)
	}
	if out[0]["role"] != "system" || out[0]["content"] != "A\n\nB\n\nC\n\nD" {
		t.Fatalf("leading system must merge all system content in order: %+v", out[0])
	}
	if out[1]["role"] != "user" || out[1]["content"] != "hi" {
		t.Fatalf("user message must be preserved after the system: %+v", out[1])
	}
}

// TestConsolidateSystemMessages_PreservesToolFlow proves tool_calls and tool-result messages pass
// through unchanged (only system messages are relocated/merged).
func TestConsolidateSystemMessages_PreservesToolFlow(t *testing.T) {
	tc := []any{map[string]any{"id": "c1", "type": "function"}}
	in := []map[string]any{
		{"role": "system", "content": "sys"},
		{"role": "user", "content": "do it"},
		{"role": "assistant", "content": "", "tool_calls": tc},
		{"role": "tool", "content": "result", "tool_call_id": "c1"},
		{"role": "assistant", "content": "done"},
	}
	out := consolidateSystemMessages(in)
	if len(out) != 5 || out[0]["role"] != "system" {
		t.Fatalf("expected system-first, same length: %+v", out)
	}
	if _, ok := out[2]["tool_calls"]; !ok {
		t.Fatalf("assistant tool_calls must be preserved: %+v", out[2])
	}
	if out[3]["role"] != "tool" || out[3]["tool_call_id"] != "c1" {
		t.Fatalf("tool result must be preserved: %+v", out[3])
	}
}

// TestConsolidateSystemMessages_NoSystemNoop proves a message list without a system message is
// returned unchanged.
func TestConsolidateSystemMessages_NoSystemNoop(t *testing.T) {
	in := []map[string]any{{"role": "user", "content": "hi"}}
	out := consolidateSystemMessages(in)
	if len(out) != 1 || out[0]["role"] != "user" {
		t.Fatalf("no-system list must be unchanged: %+v", out)
	}
}
