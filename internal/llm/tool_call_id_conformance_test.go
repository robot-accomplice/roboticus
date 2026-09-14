package llm

import "testing"

// Tool-call IDs are opaque correlation keys, but not to every consumer. Mistral's chat template
// raises "Tool call IDs should be alphanumeric strings with length 9!" and llama.cpp surfaces that
// as a 400 before the model sees the request -- 175 such events across the v1.7.0 Gate 3 run.
//
// These are the exact ID values observed in the failing run and probed directly from
// llama.cpp/Ministral-8B, so this test fails if conformance regresses on real data rather than on
// invented data.
func TestConformToolCallID_RealObservedIDs(t *testing.T) {
	observed := []string{
		"2561782006",                           // llama.cpp minted, 10 digits
		"vJIdfyOPVLTiPdEcK5w1lpHWALostelO",     // llama.cpp minted, 32 alnum
		"1",                                    // llama.cpp minted, 1 char
		"f4403c38-0c02-4362-a497-d804a2000d47", // llama.cpp minted, UUID with hyphens
		"5321",                                 // llama.cpp minted, 4 digits
		"text_list_directory",                  // OURS (tool_parsing.go:346)
		"text_bare_toolcall_1",                 // OURS (tool_parsing.go:508)
		"call_get_weather_0",                   // OURS (client_formats_unmarshal.go:193)
		"9758656", "45951065", "00000001",      // observed in the failing run
	}
	for _, id := range observed {
		got := conformToolCallID(id)
		if !toolCallIDConforms(got) {
			t.Errorf("conformToolCallID(%q) = %q, which still violates 9-char alphanumeric", id, got)
		}
	}
}

// Determinism is what lets the assistant tool_call and its tool result agree without threading any
// state between them. If it were not deterministic the two would map to different ids and the
// correlation -- the ONLY thing an id means -- would break.
func TestConformToolCallID_IsDeterministic(t *testing.T) {
	for _, id := range []string{"text_list_directory", "f4403c38-0c02-4362-a497-d804a2000d47", "1"} {
		if a, b := conformToolCallID(id), conformToolCallID(id); a != b {
			t.Errorf("conformToolCallID(%q) not deterministic: %q vs %q", id, a, b)
		}
	}
}

// An already-conforming id must pass through UNTOUCHED. Rewriting a valid id would churn ids on
// providers that are working today, for no gain.
func TestConformToolCallID_LeavesConformingIDsAlone(t *testing.T) {
	for _, id := range []string{"abc123def", "464523218", "907520354"} {
		if got := conformToolCallID(id); got != id {
			t.Errorf("conformToolCallID(%q) = %q; a conforming id must not be rewritten", id, got)
		}
	}
}

// Distinct ids must stay distinct within a request, or two different tool calls would collapse onto
// one correlation key and results would attach to the wrong call.
func TestConformToolCallID_DistinctIDsStayDistinct(t *testing.T) {
	seen := map[string]string{}
	for _, id := range []string{"text_list_directory", "text_read_file", "text_bare_toolcall_1",
		"text_bare_toolcall_2", "call_a_0", "call_b_0", "1", "2", "5321", "2561782006"} {
		got := conformToolCallID(id)
		if prev, dup := seen[got]; dup {
			t.Errorf("collision: %q and %q both map to %q", prev, id, got)
		}
		seen[got] = id
	}
}

// THE CORRELATION INVARIANT. An assistant tool_call and the tool result answering it must still
// point at each other after rewriting. This is the property the whole fix rests on: a request that
// conforms but no longer correlates is worse than the 400 it replaces.
func TestConformToolCallIDs_PreservesCorrelation(t *testing.T) {
	msgs := []Message{
		{Role: "user", Content: "list /tmp"},
		{Role: "assistant", ToolCalls: []ToolCall{
			{ID: "text_list_directory", Function: ToolCallFunc{Name: "list_directory"}},
			{ID: "f4403c38-0c02-4362-a497-d804a2000d47", Function: ToolCallFunc{Name: "read_file"}},
		}},
		{Role: "tool", ToolCallID: "text_list_directory", Content: "a.txt"},
		{Role: "tool", ToolCallID: "f4403c38-0c02-4362-a497-d804a2000d47", Content: "hello"},
	}
	out := conformToolCallIDs(msgs)
	calls := out[1].ToolCalls
	for _, id := range []string{calls[0].ID, calls[1].ID} {
		if !toolCallIDConforms(id) {
			t.Fatalf("assistant tool_call id %q does not conform", id)
		}
	}
	if out[2].ToolCallID != calls[0].ID {
		t.Errorf("correlation broken: tool result %q no longer matches call %q", out[2].ToolCallID, calls[0].ID)
	}
	if out[3].ToolCallID != calls[1].ID {
		t.Errorf("correlation broken: tool result %q no longer matches call %q", out[3].ToolCallID, calls[1].ID)
	}
	if calls[0].ID == calls[1].ID {
		t.Error("two distinct calls collapsed onto one id")
	}
	// The input must not be mutated: callers hold the original slice.
	if msgs[1].ToolCalls[0].ID != "text_list_directory" || msgs[2].ToolCallID != "text_list_directory" {
		t.Error("conformToolCallIDs mutated its input")
	}
}

// An EMPTY id is left alone. Absence is a different condition from a malformed value, and minting
// one here would manufacture a correlation key that never existed, hiding a real defect.
func TestConformToolCallIDs_LeavesEmptyIDsAlone(t *testing.T) {
	out := conformToolCallIDs([]Message{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "", Function: ToolCallFunc{Name: "x"}}}},
		{Role: "tool", ToolCallID: ""},
	})
	if out[0].ToolCalls[0].ID != "" || out[1].ToolCallID != "" {
		t.Error("an empty tool-call id must stay empty, not be invented")
	}
}

// WIRING: conformance that the request path never calls is inert. Asserted on the PROVIDER-SHAPED
// output (maps, post-normalizer) rather than the input, so it proves the conformed ids actually
// survive all the way to what gets serialised for the provider.
func TestNormalizeProviderMessages_ConformsIDs(t *testing.T) {
	res := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOpenAI,
		Messages: []Message{
			{Role: "user", Content: "hi"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "text_list_directory", Function: ToolCallFunc{Name: "list_directory"}}}},
			{Role: "tool", ToolCallID: "text_list_directory", Content: "a.txt"},
		},
	})
	if len(res.Messages) == 0 {
		t.Fatalf("no messages returned (disposition=%v reason=%q)", res.Disposition, res.Reason)
	}
	checked := 0
	for _, m := range res.Messages {
		if id, ok := m["tool_call_id"].(string); ok && id != "" {
			checked++
			if !toolCallIDConforms(id) {
				t.Errorf("provider path emitted non-conforming tool_call_id %q", id)
			}
		}
		raw, ok := m["tool_calls"].([]map[string]any)
		if !ok {
			continue
		}
		for _, tc := range raw {
			if id, ok := tc["id"].(string); ok && id != "" {
				checked++
				if !toolCallIDConforms(id) {
					t.Errorf("provider path emitted non-conforming tool_calls[].id %q", id)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no tool-call ids found in the provider payload: this test asserted nothing")
	}
}
