package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

// Recorded on arnold, turn 913c3b0f (2026-11-18, qwen3-4b-instruct-2507 on llama.cpp): the model
// emitted the same {"tool_call": {"name": "get_tool_list", ...}} object 161 times as text. Text
// recovery gave every call the id "text_get_tool_list". With duplicate ids the history cannot pair,
// so the normalizer downgraded it to a transcript: one assistant message for the calls and one
// MORE assistant message per result. The next request ended in 162 assistant messages and
// llama.cpp refused it: 400 "Cannot have 2 or more assistant messages at the end of the list."
// The turn failed on the framework's own replay, not on anything the model did next.

// Every recovered call must carry its own id. A shared id makes the call and its result
// unpairable, which forces the lossy transcript downgrade for the whole span.
func TestParseToolCallsFromText_RepeatedCallsGetDistinctIDs(t *testing.T) {
	content := `{"tool_call": {"name": "get_tool_list", "params": {"query": "local model"}}}
{"tool_call": {"name": "get_tool_list", "params": {"query": "cloud model"}}}
{"tool_call": {"name": "get_tool_list", "params": {"query": "local model"}}}`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 3 {
		t.Fatalf("recovered %d calls, want 3: %+v", len(calls), calls)
	}
	seen := map[string]bool{}
	for _, tc := range calls {
		if seen[tc.ID] {
			t.Fatalf("duplicate recovered id %q in %+v: call and result can no longer be paired", tc.ID, calls)
		}
		seen[tc.ID] = true
		if !tc.RecoveredFromText() {
			t.Fatalf("id %q lost the text-recovery provenance prefix: dispatch would trust it as native", tc.ID)
		}
	}
}

// The recorded shape: duplicate ids reach the normalizer. Whatever the cause of a downgrade
// (duplicate ids, orphans, a request with no tools), the transcript must not produce runs of
// assistant messages: llama.cpp rejects a request that ends in two or more.
func TestNormalize_DowngradedToolSpanIsOneAssistantMessage(t *testing.T) {
	const id = "text_get_tool_list"
	msgs := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "which models can I use?"},
		{
			Role:    "assistant",
			Content: `{"tool_call": {"name": "get_tool_list", "params": {"query": "local model"}}}`,
			ToolCalls: []ToolCall{
				{ID: id, Type: "function", Function: ToolCallFunc{Name: "get_tool_list", Arguments: `{"query":"local model"}`}},
				{ID: id, Type: "function", Function: ToolCallFunc{Name: "get_tool_list", Arguments: `{"query":"cloud model"}`}},
				{ID: id, Type: "function", Function: ToolCallFunc{Name: "get_tool_list", Arguments: `{"query":"local model"}`}},
			},
		},
		{Role: "tool", ToolCallID: id, Name: "get_tool_list", Content: `No tools match "local model".`},
		{Role: "tool", ToolCallID: id, Name: "get_tool_list", Content: `No tools match "cloud model".`},
		{Role: "tool", ToolCallID: id, Name: "get_tool_list", Content: `Policy denied: rate_limit`},
	}

	for _, format := range []APIFormat{FormatOpenAI, FormatOllama} {
		t.Run(string(format), func(t *testing.T) {
			c := &Client{provider: &Provider{Format: format}}
			prepared, err := c.prepareRequest(&Request{
				Model:    "qwen3-4b-instruct-2507",
				Messages: msgs,
				Tools:    []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "get_tool_list"}}},
			}, false)
			if err != nil {
				t.Fatalf("prepareRequest: %v", err)
			}
			var raw struct {
				Messages []map[string]any `json:"messages"`
			}
			if err := json.Unmarshal(prepared.body, &raw); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			for i := 1; i < len(raw.Messages); i++ {
				if raw.Messages[i-1]["role"] == "assistant" && raw.Messages[i]["role"] == "assistant" {
					t.Fatalf("messages[%d] and [%d] are both assistant; llama.cpp rejects a request that ends this way: %v", i-1, i, raw.Messages)
				}
			}
			// The merge must not drop history: the model still needs every call and result.
			last := raw.Messages[len(raw.Messages)-1]["content"].(string)
			if got := strings.Count(last, "Assistant requested tool get_tool_list"); got != 3 {
				t.Fatalf("transcript keeps %d of 3 calls: %q", got, last)
			}
			if got := strings.Count(last, "Tool result from get_tool_list"); got != 3 {
				t.Fatalf("transcript keeps %d of 3 results: %q", got, last)
			}
		})
	}
}
