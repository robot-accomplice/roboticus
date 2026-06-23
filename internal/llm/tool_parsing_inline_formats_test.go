package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestParseToolCallsFromText_AnthropicAndXMLFormats pins the tool-execution fix:
// deepseek-v4-pro emits tool calls in inline formats the parser did not recover
// (recorded in prod: 18 Anthropic-style <function_calls><invoke>, 15 XML-attribute
// <tool_call name=...>), so the calls leaked as text and the tools never executed,
// then the agent reported "tool not available" / "can't reach it". The parser must
// recover both, like it already does for the DSML and JSON formats.
func TestParseToolCallsFromText_AnthropicAndXMLFormats(t *testing.T) {
	cases := []struct {
		name, content, wantTool, argKey, argVal string
	}{
		{
			name:     "anthropic_function_calls",
			content:  "Let me query them directly.\n\n<function_calls>\n<invoke name=\"recall_memory\">\n<parameter name=\"query\">unresolved_question 93917c6f12d2eb7e92dab7fe0bd83465</parameter>\n</invoke>\n</function_calls>",
			wantTool: "recall_memory",
			argKey:   "query",
			argVal:   "unresolved_question 93917c6f12d2eb7e92dab7fe0bd83465",
		},
		{
			name:     "xml_attribute_tool_call",
			content:  "to check the memory database structure.\n\n<tool_call name=\"recall_memory\">\n  <param name=\"query\">unresolved_question session:4fddc5c716cbc1d8d9b317d898f18ccf importance:8</param>\n  <param name=\"max_results\">5</param>\n</tool_call>",
			wantTool: "recall_memory",
			argKey:   "query",
			argVal:   "unresolved_question session:4fddc5c716cbc1d8d9b317d898f18ccf importance:8",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := ParseToolCallsFromText(tc.content)
			if len(calls) == 0 {
				t.Fatalf("expected a recovered tool call from inline %s format, got none (call leaked, tool never executes)", tc.name)
			}
			if calls[0].Function.Name != tc.wantTool {
				t.Fatalf("tool name = %q, want %q", calls[0].Function.Name, tc.wantTool)
			}
			var args map[string]string
			if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &args); err != nil {
				t.Fatalf("arguments not valid JSON: %v (%q)", err, calls[0].Function.Arguments)
			}
			if args[tc.argKey] != tc.argVal {
				t.Fatalf("arg[%s] = %q, want %q", tc.argKey, args[tc.argKey], tc.argVal)
			}
			// Once recovered, the raw syntax must not leak back into user-visible text.
			if stripped := StripToolCallsFromText(tc.content); strings.Contains(stripped, "<invoke") ||
				strings.Contains(stripped, "<tool_call name") || strings.Contains(stripped, "<function_calls") {
				t.Fatalf("recovered inline tool call still leaks raw syntax after strip: %q", stripped)
			}
		})
	}
}
