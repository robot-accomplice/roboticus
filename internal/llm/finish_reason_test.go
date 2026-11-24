// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// B3: normalizeFinishReason maps every provider's raw vocabulary onto the
// canonical {stop, length, tool_calls} set. WHY: qualityFromResponse keys on
// the canonical "length" to apply the truncation penalty; without normalization
// a truncated Anthropic/Google response (max_tokens / MAX_TOKENS) would escape
// the penalty that an identical OpenAI response ("length") incurs.
func TestNormalizeFinishReason_CanonicalMapping(t *testing.T) {
	cases := []struct {
		format APIFormat
		raw    string
		want   string
	}{
		{FormatAnthropic, "max_tokens", FinishReasonLength},
		{FormatAnthropic, "end_turn", FinishReasonStop},
		{FormatAnthropic, "stop_sequence", FinishReasonStop},
		{FormatAnthropic, "tool_use", FinishReasonToolCalls},
		{FormatGoogle, "MAX_TOKENS", FinishReasonLength},
		{FormatGoogle, "STOP", FinishReasonStop},
		{FormatOpenAI, "length", FinishReasonLength},
		{FormatOpenAI, "stop", FinishReasonStop},
		{FormatOpenAI, "tool_calls", FinishReasonToolCalls},
		{FormatOllama, "length", FinishReasonLength},
		{FormatAnthropic, "", ""},
		{FormatGoogle, "SAFETY", "SAFETY"}, // unknown passes through
	}
	for _, tc := range cases {
		if got := normalizeFinishReason(tc.format, tc.raw); got != tc.want {
			t.Errorf("normalizeFinishReason(%s, %q) = %q, want %q", tc.format, tc.raw, got, tc.want)
		}
	}
}

// B3: the unmarshal boundary sets the canonical reason so the truncation penalty
// fires for a truncated Anthropic response. Before the fix the raw "max_tokens"
// leaked through and qualityFromResponse never matched "length" (RED).
func TestUnmarshalAnthropic_TruncationTriggersLengthPenalty(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatAnthropic}}
	body := `{
		"id": "msg-trunc",
		"model": "claude-3",
		"content": [{"type": "text", "text": "this answer was cut off"}],
		"stop_reason": "max_tokens",
		"usage": {"input_tokens": 8, "output_tokens": 50}
	}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.FinishReason != FinishReasonLength {
		t.Fatalf("Anthropic max_tokens normalized to %q, want %q", resp.FinishReason, FinishReasonLength)
	}

	// Prove the cross-provider scoring consistency: same finish reason and token
	// shape yields the same (penalized) score for Anthropic as for OpenAI.
	openAIEquiv := &Response{FinishReason: "length", Usage: Usage{OutputTokens: 50}}
	if got, want := qualityFromResponse(resp), qualityFromResponse(openAIEquiv); got != want {
		t.Fatalf("truncated Anthropic score %v != OpenAI score %v (penalty did not fire uniformly)", got, want)
	}
}

func TestUnmarshalGoogle_TruncationNormalizesToLength(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatGoogle}}
	body := `{
		"candidates": [{"content": {"parts": [{"text": "truncated"}]}, "finishReason": "MAX_TOKENS"}],
		"usageMetadata": {"promptTokenCount": 5, "candidatesTokenCount": 40}
	}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.FinishReason != FinishReasonLength {
		t.Fatalf("Google MAX_TOKENS normalized to %q, want %q", resp.FinishReason, FinishReasonLength)
	}
}

func TestUnmarshalAnthropic_EndTurnNormalizesToStop(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatAnthropic}}
	body := `{"id":"m","model":"c","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.FinishReason != FinishReasonStop {
		t.Fatalf("Anthropic end_turn normalized to %q, want %q", resp.FinishReason, FinishReasonStop)
	}
}

func TestUnmarshalAnthropic_ToolUseNormalizesToToolCalls(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatAnthropic}}
	body := `{"id":"m","model":"c","content":[{"type":"tool_use","id":"t1","name":"search","input":{"q":"x"}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.FinishReason != FinishReasonToolCalls {
		t.Fatalf("Anthropic tool_use normalized to %q, want %q", resp.FinishReason, FinishReasonToolCalls)
	}
}

// B3: the Anthropic stream path hardcodes a finish reason on message_stop; it
// must emit the canonical "stop", not the raw "end_turn".
func TestUnmarshalAnthropicChunk_MessageStopNormalizesToStop(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatAnthropic}}
	chunk, err := c.unmarshalStreamChunk([]byte(`{"type":"message_stop"}`))
	if err != nil {
		t.Fatalf("unmarshal chunk: %v", err)
	}
	if chunk.FinishReason != FinishReasonStop {
		t.Fatalf("Anthropic stream message_stop finish reason = %q, want %q", chunk.FinishReason, FinishReasonStop)
	}
}

func TestUnmarshalGoogleChunk_NormalizesFinishReason(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatGoogle}}
	chunk, err := c.unmarshalStreamChunk([]byte(`{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"MAX_TOKENS"}]}`))
	if err != nil {
		t.Fatalf("unmarshal chunk: %v", err)
	}
	if chunk.FinishReason != FinishReasonLength {
		t.Fatalf("Google stream MAX_TOKENS finish reason = %q, want %q", chunk.FinishReason, FinishReasonLength)
	}
}

// B2: a FormatOllama request with a tool-result message in history marshals to
// the OpenAI-compatible shape the /v1/chat/completions endpoint actually
// requires (tool_call_id + name), NOT the ollama-native tool_name/no-id shape.
func TestMarshalOllama_ToolResultUsesOpenAICompatShape(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOllama}}
	req := &Request{
		Model: "llama3",
		Tools: []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "search"}}},
		Messages: []Message{
			{Role: "user", Content: "hello"},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID: "call_1", Type: "function",
				Function: ToolCallFunc{Name: "search", Arguments: `{"query":"hello"}`},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "done"},
		},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	toolMsg := raw["messages"].([]any)[2].(map[string]any)
	// Correlation, not a literal: ids are conformed at the provider boundary. The shape under test
	// (tool_call_id + name, never native tool_name) is unaffected.
	assistant := raw["messages"].([]any)[1].(map[string]any)
	calls, _ := assistant["tool_calls"].([]any)
	if len(calls) == 0 {
		t.Fatal("assistant message carries no tool_calls")
	}
	wantID, _ := calls[0].(map[string]any)["id"].(string)
	if wantID == "" || toolMsg["tool_call_id"] != wantID {
		t.Fatalf("ollama tool result tool_call_id = %v, want it to match the assistant call id %q",
			toolMsg["tool_call_id"], wantID)
	}
	if toolMsg["name"] != "search" {
		t.Fatalf("ollama tool result name = %v, want search", toolMsg["name"])
	}
	if _, exists := toolMsg["tool_name"]; exists {
		t.Fatalf("ollama tool result must not carry native tool_name field: %v", toolMsg)
	}
}
