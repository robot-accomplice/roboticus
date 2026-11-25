package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

// KOP-422. A model that hits the output-token limit inside a write_file call
// emits arguments that stop mid-string. The agent rejects the call but keeps
// the assistant message in the turn history. The next provider request then
// carried those bytes verbatim, and llama-server rejected the WHOLE request:
// 500 "Failed to parse tool call arguments as JSON". The turn died on a
// request defect that was ours, not the provider's.
//
// The outbound boundary must never emit a structured tool call whose arguments
// are not valid JSON, for any provider format. The model must still see what
// it tried and why it failed, and the attempt event must say a repair ran.
func TestNormalizeProviderMessages_TruncatedToolArgsNeverReachTheWire(t *testing.T) {
	truncated := `{"path":"a.md","content":"# T`
	for _, format := range []APIFormat{FormatOpenAI, FormatOllama} {
		t.Run(string(format), func(t *testing.T) {
			result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
				Format: format,
				Messages: []Message{
					{Role: "user", Content: "write the doc"},
					{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Type: "function", Function: ToolCallFunc{Name: "write_file", Arguments: truncated}}}},
					{Role: "tool", ToolCallID: "call_1", Name: "write_file", Content: "[Tool write_file rejected]: malformed structured arguments"},
					{Role: "user", Content: "continue"},
				},
			})
			if result.Disposition == ToolMessageTransformFailed {
				t.Fatalf("one truncated historical tool call failed the whole request: %+v", result)
			}
			wire, err := json.Marshal(result.Messages)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			// Type-independent: no normalizer may emit a tool_calls field for this history.
			if strings.Contains(string(wire), `"tool_calls"`) {
				t.Fatalf("the truncated call is still a structured tool call on the wire: %s", wire)
			}
			if !strings.Contains(string(wire), "Tool result from write_file") || !strings.Contains(string(wire), "rejected") {
				t.Fatalf("the model lost the record of the failed call and its rejection: %s", wire)
			}
			if result.Fidelity != ToolMessageRepaired {
				t.Fatalf("fidelity = %v, want repaired: the history was changed", result.Fidelity)
			}
			if !strings.Contains(result.Reason, "invalid JSON") || !strings.Contains(result.Reason, "write_file") {
				t.Fatalf("reason %q must name the repair and the tool for the attempt event", result.Reason)
			}
		})
	}
}

// Control: valid arguments must stay structured. A repair that downgraded every
// call would also pass the test above and silently cost every provider its tool history.
func TestNormalizeProviderMessages_ValidToolArgsStayStructured(t *testing.T) {
	for _, format := range []APIFormat{FormatOpenAI, FormatOllama} {
		t.Run(string(format), func(t *testing.T) {
			result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
				Format: format,
				Messages: []Message{
					{Role: "user", Content: "write the doc"},
					{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Type: "function", Function: ToolCallFunc{Name: "write_file", Arguments: `{"path":"a.md","content":"# T"}`}}}},
					{Role: "tool", ToolCallID: "call_1", Name: "write_file", Content: "ok"},
					{Role: "user", Content: "continue"},
				},
			})
			wire, _ := json.Marshal(result.Messages)
			if !strings.Contains(string(wire), `"tool_calls"`) {
				t.Fatalf("a valid tool call was downgraded: %s", wire)
			}
			if strings.Contains(result.Reason, "invalid JSON") {
				t.Fatalf("repair reported on valid history: %q", result.Reason)
			}
		})
	}
}
