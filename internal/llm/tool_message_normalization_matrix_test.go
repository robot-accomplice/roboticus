package llm

import (
	"testing"
)

// TestToolMessageNormalization_EndpointContractMatrix is the serializer<->endpoint
// coherency guard for the whole APIFormat set. The ollama bug class it exists to
// catch: a per-format normalizer emits a tool_calls / tool-result wire shape that
// the ENDPOINT the format is routed to (client_url.go) rejects — e.g. ollama
// emitting native object-args + tool_name while routed to the OpenAI-compatible
// /v1/chat/completions endpoint, which requires string args + tool_call_id.
//
// Single source: the format->endpoint mapping comes from endpointKindForFormat
// (the same function requestURL uses to choose the HTTP path), and each endpoint's
// required tool wire shape is declared once in endpointToolContracts below. The
// test normalizes a fixture (assistant tool_call immediately paired with its
// tool-result) for EVERY APIFormat and asserts the produced shape conforms to the
// contract of that format's routed endpoint. If a normalizer drifts back to a
// shape its endpoint rejects, this fails the build.

// endpointToolWireShape describes what tool-args / tool-result wire shape an
// endpoint requires. Declared once per endpoint (keyed off endpointKind), so the
// contract is not hand-typed per format.
type endpointToolWireShape struct {
	// structuredToolCalls is true if the endpoint replays assistant tool calls as
	// a structured tool_calls array (vs flattening tool history into text). When
	// true, the assistant message MUST carry a tool_calls field; when false it MUST
	// NOT, and no message may carry tool_call_id / tool_name.
	structuredToolCalls bool
	// argumentsIsString is true if (structured) function.arguments must be a JSON
	// STRING rather than an object. The OpenAI-compatible endpoint rejects object
	// args with HTTP 400.
	argumentsIsString bool
	// toolResultKey is the key the endpoint keys a tool-result message on when
	// structured ("tool_call_id" for the OpenAI-compatible endpoint). Empty when
	// the endpoint does not replay structured tool results.
	toolResultKey string
}

// endpointToolContracts is the single source for "what tool wire shape does
// endpoint X require". Keyed off endpointKind (client_url.go), so the test and the
// routing decision share one mapping.
var endpointToolContracts = map[endpointKind]endpointToolWireShape{
	endpointOpenAIChat: {
		structuredToolCalls: true,
		argumentsIsString:   true,
		toolResultKey:       "tool_call_id",
	},
	endpointOpenAIResponses: {
		// Shares the OpenAI-compatible message normalizer; its intermediate shape is
		// string args + tool_call_id (the Responses marshaler then projects it).
		structuredToolCalls: true,
		argumentsIsString:   true,
		toolResultKey:       "tool_call_id",
	},
	endpointAnthropicMessages: {
		// Tool history flattened to text transcripts; no structured tool fields.
		structuredToolCalls: false,
	},
	endpointGoogleGenerate: {
		structuredToolCalls: false,
	},
}

func TestToolMessageNormalization_EndpointContractMatrix(t *testing.T) {
	formats := []APIFormat{
		FormatOpenAI,
		FormatOpenAIResponses,
		FormatAnthropic,
		FormatGoogle,
		FormatOllama,
	}
	for _, format := range formats {
		t.Run(string(format), func(t *testing.T) {
			endpoint := endpointKindForFormat(format)
			contract, ok := endpointToolContracts[endpoint]
			if !ok {
				t.Fatalf("no endpoint tool contract declared for endpoint %q (format %q)", endpoint, format)
			}

			result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
				Format: format,
				Messages: []Message{
					{Role: "user", Content: "write the note"},
					{Role: "assistant", ToolCalls: []ToolCall{{
						ID:   "call_1",
						Type: "function",
						Function: ToolCallFunc{
							Name:      "obsidian_write",
							Arguments: `{"path":"note.md","content":"# Note"}`,
						},
					}}},
					{Role: "tool", ToolCallID: "call_1", Name: "obsidian_write", Content: "wrote 7 bytes"},
				},
			})
			if result.Disposition == ToolMessageTransformFailed || result.Disposition == ToolMessageNoQualifiedTransformer {
				t.Fatalf("normalization failed for %q: disposition=%q reason=%q", format, result.Disposition, result.Reason)
			}

			assertEndpointContract(t, format, endpoint, contract, result.Messages)
		})
	}
}

func assertEndpointContract(t *testing.T, format APIFormat, endpoint endpointKind, contract endpointToolWireShape, msgs []map[string]any) {
	t.Helper()

	if !contract.structuredToolCalls {
		// Text-flattening endpoints must not leak ANY structured tool field; tool
		// history must be downgraded to text transcripts.
		for i, m := range msgs {
			if _, ok := m["tool_calls"]; ok {
				t.Fatalf("format %q -> endpoint %q is text-flattening but message[%d] leaked tool_calls: %v", format, endpoint, i, m)
			}
			if _, ok := m["tool_call_id"]; ok {
				t.Fatalf("format %q -> endpoint %q is text-flattening but message[%d] leaked tool_call_id: %v", format, endpoint, i, m)
			}
			if _, ok := m["tool_name"]; ok {
				t.Fatalf("format %q -> endpoint %q is text-flattening but message[%d] leaked tool_name: %v", format, endpoint, i, m)
			}
			if m["role"] == "tool" {
				t.Fatalf("format %q -> endpoint %q is text-flattening but message[%d] leaked role=tool: %v", format, endpoint, i, m)
			}
		}
		return
	}

	// Structured endpoints: find the assistant tool_calls and the tool-result.
	assistant := findMessageWithKey(msgs, "tool_calls")
	if assistant == nil {
		t.Fatalf("format %q -> endpoint %q requires structured tool_calls but no message carries them: %v", format, endpoint, msgs)
	}
	toolCalls := coerceMapSlice(t, assistant["tool_calls"])
	if len(toolCalls) == 0 {
		t.Fatalf("format %q -> endpoint %q: assistant tool_calls empty: %v", format, endpoint, assistant)
	}
	fn, ok := toolCalls[0]["function"].(map[string]any)
	if !ok {
		t.Fatalf("format %q -> endpoint %q: tool call has no function map: %v", format, endpoint, toolCalls[0])
	}
	if contract.argumentsIsString {
		args, isStr := fn["arguments"].(string)
		if !isStr {
			t.Fatalf("format %q -> endpoint %q requires function.arguments as a JSON STRING but got %T (%v) — the endpoint rejects object args with HTTP 400", format, endpoint, fn["arguments"], fn["arguments"])
		}
		if args == "" {
			t.Fatalf("format %q -> endpoint %q: function.arguments string is empty: %v", format, endpoint, fn)
		}
	}

	// Tool-result message must be keyed on the endpoint's tool-result key, and must
	// NOT carry the native ollama tool_name (which the OpenAI-compatible endpoint
	// ignores / does not honor).
	toolResult := findMessageWithKey(msgs, contract.toolResultKey)
	if toolResult == nil {
		t.Fatalf("format %q -> endpoint %q requires tool-result keyed on %q but no message carries it: %v", format, endpoint, contract.toolResultKey, msgs)
	}
	if id, _ := toolResult[contract.toolResultKey].(string); id == "" {
		t.Fatalf("format %q -> endpoint %q: tool-result %q is empty: %v", format, endpoint, contract.toolResultKey, toolResult)
	}
	if _, leaked := toolResult["tool_name"]; leaked {
		t.Fatalf("format %q -> endpoint %q: tool-result leaked native tool_name (endpoint does not honor it): %v", format, endpoint, toolResult)
	}
}

func findMessageWithKey(msgs []map[string]any, key string) map[string]any {
	for _, m := range msgs {
		if _, ok := m[key]; ok {
			return m
		}
	}
	return nil
}

// coerceMapSlice normalizes a tool_calls value to []map[string]any. Normalizers
// build it as []map[string]any, but accept []any defensively.
func coerceMapSlice(t *testing.T, v any) []map[string]any {
	t.Helper()
	if typed, ok := v.([]map[string]any); ok {
		return typed
	}
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("tool_calls is %T, want []map[string]any or []any", v)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("tool_calls item is %T, want map[string]any", item)
		}
		out = append(out, m)
	}
	return out
}
