package agent

import (
	"testing"

	"roboticus/internal/llm"
)

// Golden parity gate for collapsing the agent-layer text fallback onto llm.ParseToolCallsFromText.
//
// loop_textfallback.go carries its own candidate-discovery (balancedJSONObjectCandidates,
// fencedCodeBlocks, fallbackToolArguments, the textFallbackToolCallEnvelope type...) that duplicates
// the llm layer's matchers. Two parsers means two format-coverage sets that drift: the Qwen2.5 bare
// tag was invisible to BOTH, and had to be fixed in one and would have been missed in the other.
//
// Before deleting the private helpers, pin what the old path accepted, so delegation cannot silently
// narrow coverage. Each case below is a shape the agent-layer discovery resolved.
func TestTextFallbackParity_SharedParserCoversOldShapes(t *testing.T) {
	cases := []struct {
		name     string
		content  string
		wantName string
	}{
		{
			name:     "d1: {\"tool_call\": {...}} envelope",
			content:  `{"tool_call": {"name": "browser_click", "arguments": {"ref": "e9"}}}`,
			wantName: "browser_click",
		},
		{
			name:     "d2: {\"tool_calls\": [...]} envelope",
			content:  `{"tool_calls": [{"name": "browser_click", "arguments": {"ref": "e9"}}]}`,
			wantName: "browser_click",
		},
		{
			name:     "a: \"params\" as an alias for \"arguments\"",
			content:  `{"tool_call": {"name": "browser_click", "params": {"ref": "e9"}}}`,
			wantName: "browser_click",
		},
		{
			name:     "b: JSON-string-wrapped arguments",
			content:  `{"tool_call": {"name": "browser_click", "arguments": "{\"ref\":\"e9\"}"}}`,
			wantName: "browser_click",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := llm.ParseToolCallsFromText(tc.content)
			if len(got) == 0 {
				t.Fatalf("shared parser resolves nothing for a shape the agent layer accepted: %s\n"+
					"delegating would NARROW coverage; close the gap in tool_parsing.go first", tc.content)
			}
			if got[0].Function.Name != tc.wantName {
				t.Errorf("name = %q, want %q", got[0].Function.Name, tc.wantName)
			}
		})
	}
}

// Case (c) from the dedup spec -- fenced code blocks -- recorded here as a DECISION, not a test.
//
// The agent-layer discovery scanned fenced blocks. The shared parser applies its provenance
// redaction ONLY to the XML family (see ParseToolCallsFromText: the XML matchers and the bare tag
// take `unquoted`, while DSML / marked-JSON / the end-scan take raw content). That asymmetry is
// deliberate: models routinely fence a JSON tool call legitimately, whereas inline XML tool syntax
// in prose is usually the model DISPLAYING it.
//
// So delegating changes nothing for fenced JSON (both paths accept it), and correctly narrows fenced
// <tool_call> blocks, which the llm layer redacts on purpose -- see
// TestParseToolCallsFromText_QwenBareTag_RespectsProvenance in internal/llm. Nothing to assert here;
// this comment exists so the next reader does not "fix" the asymmetry by accident.
