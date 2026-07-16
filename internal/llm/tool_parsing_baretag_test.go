package llm

import (
	"strings"
	"testing"
)

// Qwen2.5 / ChatML / Hermes emit an ATTRIBUTE-LESS tool-call block. This is the documented contract
// of the model family we bundle and pin as the local chat host: the GGUF's own jinja template tells
// the model, verbatim, "return a json object with function name and arguments within
// <tool_call></tool_call> XML tags".
//
// We could not parse it. Both content fallbacks were keyed on markers this dialect never emits
// (a quoted "tool_call" JSON key, or an attributed <tool_call name="...">, which is a deepseek
// shape), so the parser was SKIPPED rather than failed. The loop then saw a turn with no tool calls,
// concluded the agent was finished, and terminated MID-TASK -- twice during a live web-actuation
// run, at the point of filling a form field.
func TestParseToolCallsFromText_QwenBareTag(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		wantName string
		wantArg  string
	}{
		{
			name:     "well-formed block",
			content:  "<tool_call>\n" + `{"name": "browser_click", "arguments": {"ref": "e9"}}` + "\n</tool_call>",
			wantName: "browser_click",
			wantArg:  "e9",
		},
		{
			// Recorded verbatim from an functional-gate run. llama-server consumed the OPENER, began its own
			// tool-call parse, hit the model's junk token, aborted, and returned the remainder as
			// content with finish_reason=stop -- which is why the closer arrives orphaned and why
			// recovery must be able to scan back from a lone </tool_call>.
			name: "orphaned closer with junk before the JSON (real capture)",
			content: "Next, I will fill in the country field:\n Ronaldo\n" +
				`{"name": "browser_type", "arguments": {"ref": "e87", "text": "Switzerland"}}` + "\n</tool_call>",
			wantName: "browser_type",
			wantArg:  "e87",
		},
		{
			name: "orphaned closer, second real capture",
			content: "Proceeding with step 1:\n Ronaldo\n" +
				`{"name": "browser_click", "arguments": {"ref": "e9"}}` + "\n</tool_call>",
			wantName: "browser_click",
			wantArg:  "e9",
		},
		{
			name:     "prose before a well-formed block",
			content:  "I will click the apply button.\n<tool_call>\n" + `{"name": "browser_click", "arguments": {"ref": "e42"}}` + "\n</tool_call>",
			wantName: "browser_click",
			wantArg:  "e42",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !containsTextToolCallMarker(tt.content) {
				t.Fatalf("marker gate rejected the content, so the parser never runs: the tool call is " +
					"silently dropped and the agent loop treats the turn as a final answer")
			}
			calls := ParseToolCallsFromText(tt.content)
			if len(calls) == 0 {
				t.Fatalf("no tool call recovered from %q", tt.content)
			}
			if calls[0].Function.Name != tt.wantName {
				t.Errorf("name = %q, want %q", calls[0].Function.Name, tt.wantName)
			}
			if !strings.Contains(calls[0].Function.Arguments, tt.wantArg) {
				t.Errorf("arguments = %q, want them to carry %q", calls[0].Function.Arguments, tt.wantArg)
			}
		})
	}
}

// The provenance gate must still hold for this dialect: a model DISPLAYING tool syntax is not
// invoking it. This matters more for the bare tag than for any other shape, because the Qwen
// template puts a literal <tool_call> example in the system prompt -- so the model has the syntax
// in front of it and echoing it back must never actuate.
func TestParseToolCallsFromText_QwenBareTag_RespectsProvenance(t *testing.T) {
	quoted := "Here is how you would call it:\n```\n<tool_call>\n" +
		`{"name": "browser_click", "arguments": {"ref": "e9"}}` + "\n</tool_call>\n```"
	if calls := ParseToolCallsFromText(quoted); len(calls) != 0 {
		t.Errorf("a FENCED example was executed as a real call (%d recovered): the model was showing "+
			"tool syntax, not invoking it", len(calls))
	}
}

// A recovered call must also be REMOVED from the content. Otherwise the raw JSON, the model's junk
// token, and the orphaned closer survive into the user-visible reply and into the next turn's
// history, where they are both noise and a re-parse hazard.
func TestStripToolCallsFromText_QwenBareTag(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{
			name:    "well-formed block",
			content: "I will click apply.\n<tool_call>\n" + `{"name": "browser_click", "arguments": {"ref": "e9"}}` + "\n</tool_call>",
		},
		{
			name: "orphaned closer with junk (real capture)",
			content: "Next, I will fill in the country field:\n Ronaldo\n" +
				`{"name": "browser_type", "arguments": {"ref": "e87", "text": "Switzerland"}}` + "\n</tool_call>",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := StripToolCallsFromText(tt.content)
			for _, leftover := range []string{"</tool_call>", "<tool_call>", `"name"`, `"arguments"`} {
				if strings.Contains(got, leftover) {
					t.Errorf("stripped content still carries %q: %q", leftover, got)
				}
			}
		})
	}
}
