package llm

import "testing"

// TestConsolidateSystemMessages_StrictTemplateShape reproduces the captured Ministral failure shape
// (system,system,user,system,system) and proves it becomes ONE leading system + the user, which strict
// Mistral templates accept. The leading run is the system prompt; the trailing notes stay after the
// user turn they follow (as user-role content), so no system content is lost and none moves forward.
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
	if out[0]["role"] != "system" || out[0]["content"] != "A\n\nB" {
		t.Fatalf("leading system must hold only the leading system run: %+v", out[0])
	}
	if out[1]["role"] != "user" || out[1]["content"] != "hi\n\nC\n\nD" {
		t.Fatalf("trailing system notes must follow the user turn, in order: %+v", out[1])
	}
	if in[2]["content"] != "hi" {
		t.Fatalf("the caller's message must not be mutated: %+v", in[2])
	}
}

// KOP-398: llama-server reuses its KV cache only for the byte-identical prompt prefix. On loyd a
// 308 s turn lost the cache on 3 of 8 rounds because per-round notes (anti-fade reminder,
// continuation and hydration notes) were merged into message 0. Across rounds of one turn, where
// history grows and only the notes change, the first message must stay byte-identical, and no
// system role may appear after it (strict templates reject that).
func TestConsolidateSystemMessages_RoundNotesDoNotChangeThePrefix(t *testing.T) {
	tc := []any{map[string]any{"id": "c1", "type": "function"}}
	base := []map[string]any{
		{"role": "system", "content": "persona"},
		{"role": "system", "content": "tools policy"},
		{"role": "user", "content": "show me the draft"},
	}
	round1 := append(append([]map[string]any{}, base...),
		map[string]any{"role": "system", "content": "REMAINING WORK: read the draft"})
	round2 := append(append([]map[string]any{}, base...),
		map[string]any{"role": "assistant", "content": "", "tool_calls": tc},
		map[string]any{"role": "tool", "content": "draft body", "tool_call_id": "c1"},
		map[string]any{"role": "system", "content": "Reminder: answer the user"},
		map[string]any{"role": "system", "content": "Continue: the tool result is above"})

	out1, out2 := consolidateSystemMessages(round1), consolidateSystemMessages(round2)
	if out1[0]["content"] != out2[0]["content"] || out1[0]["content"] != "persona\n\ntools policy" {
		t.Fatalf("message 0 changed between rounds:\n r1 %q\n r2 %q", out1[0]["content"], out2[0]["content"])
	}
	for _, out := range [][]map[string]any{out1, out2} {
		for i, m := range out[1:] {
			if m["role"] == "system" {
				t.Fatalf("system role at index %d: %+v", i+1, out)
			}
		}
	}
	last := out2[len(out2)-1]
	if last["role"] != "user" || last["content"] != "Reminder: answer the user\n\nContinue: the tool result is above" {
		t.Fatalf("notes after a tool result must become one user message at the tail: %+v", last)
	}
	if out2[3]["role"] != "tool" || out2[3]["tool_call_id"] != "c1" {
		t.Fatalf("tool result must stay in place: %+v", out2)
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
