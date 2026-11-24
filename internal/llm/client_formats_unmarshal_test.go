// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPrepareRequest_TextOnlyProviderFormatsDowngradeMalformedToolHistory(t *testing.T) {
	formats := []APIFormat{FormatAnthropic, FormatGoogle}
	for _, format := range formats {
		t.Run(string(format), func(t *testing.T) {
			c := &Client{provider: &Provider{Format: format}}
			data, err := c.marshalRequest(&Request{
				Model: "test-model",
				Messages: []Message{
					{Role: "user", Content: "continue"},
					{Role: "assistant", ToolCalls: []ToolCall{{
						ID:       "glob_files:2",
						Type:     "function",
						Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"**/*.md"}`},
					}}},
					{Role: "tool", ToolCallID: "glob_files:6", Name: "glob_files", Content: "orphaned late result"},
				},
			})
			if err != nil {
				t.Fatalf("marshalRequest: %v", err)
			}
			body := string(data)
			for _, forbidden := range []string{"tool_call_id", "tool_calls", `"role":"tool"`, "glob_files:2", "glob_files:6"} {
				if strings.Contains(body, forbidden) {
					t.Fatalf("provider payload leaked %q for %s: %s", forbidden, format, body)
				}
			}
			if !strings.Contains(body, "Assistant requested tool glob_files") {
				t.Fatalf("provider payload missing transcript repair for %s: %s", format, body)
			}
			if !strings.Contains(body, "Tool result from glob_files") {
				t.Fatalf("provider payload missing orphaned tool transcript for %s: %s", format, body)
			}
		})
	}
}

func TestUnmarshalGoogleResponse_ModelField(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatGoogle}}
	body := `{
		"modelVersion": "gemini-1.5-pro-001",
		"candidates": [{"content": {"parts": [{"text": "hi"}]}, "finishReason": "STOP"}],
		"usageMetadata": {"promptTokenCount": 5, "candidatesTokenCount": 3}
	}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Model != "gemini-1.5-pro-001" {
		t.Errorf("Model = %q, want gemini-1.5-pro-001", resp.Model)
	}

	// Fallback to "model" field when modelVersion is empty.
	body2 := `{
		"model": "gemini-pro",
		"candidates": [{"content": {"parts": [{"text": "hi"}]}, "finishReason": "STOP"}],
		"usageMetadata": {"promptTokenCount": 5, "candidatesTokenCount": 3}
	}`
	resp2, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body2)), "")
	if err != nil {
		t.Fatalf("unmarshal fallback: %v", err)
	}
	if resp2.Model != "gemini-pro" {
		t.Errorf("Model fallback = %q, want gemini-pro", resp2.Model)
	}
}

func TestUnmarshalGoogleResponse_FunctionCallParsing(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatGoogle}}
	body := `{
		"modelVersion": "gemini-pro",
		"candidates": [{"content": {"parts": [{"functionCall": {"name": "get_weather", "args": {"city": "SF"}}}]}, "finishReason": "STOP"}],
		"usageMetadata": {"promptTokenCount": 5, "candidatesTokenCount": 3}
	}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(resp.ToolCalls))
	}
	if resp.ToolCalls[0].Function.Name != "get_weather" {
		t.Errorf("tool name = %q", resp.ToolCalls[0].Function.Name)
	}
}

func TestUnmarshalOpenAIResponse(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	body := `{
		"id": "chatcmpl-123",
		"model": "gpt-4",
		"choices": [{"message": {"role": "assistant", "content": "Hello!"}, "finish_reason": "stop"}],
		"usage": {"prompt_tokens": 10, "completion_tokens": 5}
	}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Content != "Hello!" {
		t.Errorf("content = %s", resp.Content)
	}
	if resp.Usage.InputTokens != 10 {
		t.Errorf("input tokens = %d", resp.Usage.InputTokens)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("finish_reason = %s", resp.FinishReason)
	}
}

func TestUnmarshalOpenAIResponse_PreservesReasoningContent(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	body := `{
		"id": "chatcmpl-123",
		"model": "deepseek-v4-pro",
		"choices": [{
			"message": {
				"role": "assistant",
				"content": "",
				"reasoning_content": "I need a tool result.",
				"tool_calls": [{
					"id": "call_1",
					"type": "function",
					"function": {"name": "search", "arguments": "{\"query\":\"x\"}"}
				}]
			},
			"finish_reason": "tool_calls"
		}],
		"usage": {"prompt_tokens": 10, "completion_tokens": 5}
	}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.ReasoningContent != "I need a tool result." {
		t.Fatalf("reasoning content = %q", resp.ReasoningContent)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(resp.ToolCalls))
	}
}

func TestUnmarshalAnthropicResponse(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatAnthropic}}
	body := `{
		"id": "msg-123",
		"model": "claude-3",
		"content": [{"type": "text", "text": "Hi there!"}],
		"stop_reason": "end_turn",
		"usage": {"input_tokens": 8, "output_tokens": 3}
	}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Content != "Hi there!" {
		t.Errorf("content = %s", resp.Content)
	}
	if resp.Usage.OutputTokens != 3 {
		t.Errorf("output tokens = %d", resp.Usage.OutputTokens)
	}
}

func TestUnmarshalOllamaResponse_UsesOpenAIFormat(t *testing.T) {
	// FormatOllama now routes to OpenAI-compatible response parsing (Rust parity).
	// Ollama's /v1/chat/completions returns OpenAI-format responses.
	c := &Client{provider: &Provider{Format: FormatOllama}}
	body := `{"id":"chatcmpl-1","model":"llama3","choices":[{"message":{"role":"assistant","content":"Ollama says hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":3}}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Content != "Ollama says hi" {
		t.Errorf("content = %s", resp.Content)
	}
	if resp.Usage.OutputTokens != 3 {
		t.Errorf("output tokens = %d, want 3", resp.Usage.OutputTokens)
	}
}

func TestUnmarshalGoogleResponse(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatGoogle}}
	body := `{
		"candidates": [{"content": {"parts": [{"text": "Google says hi"}]}, "finishReason": "STOP"}],
		"usageMetadata": {"promptTokenCount": 5, "candidatesTokenCount": 3}
	}`
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Content != "Google says hi" {
		t.Errorf("content = %s", resp.Content)
	}
	if resp.Usage.InputTokens != 5 {
		t.Errorf("input tokens = %d", resp.Usage.InputTokens)
	}
}

func TestUnmarshalOpenAIChunk(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	data := `{"choices":[{"delta":{"content":"Hello"},"finish_reason":null}]}`
	chunk, err := c.unmarshalStreamChunk([]byte(data))
	if err != nil {
		t.Fatalf("unmarshal chunk: %v", err)
	}
	if chunk.Delta != "Hello" {
		t.Errorf("delta = %s", chunk.Delta)
	}
}

func TestUnmarshalAnthropicChunk(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatAnthropic}}
	data := `{"type":"content_block_delta","delta":{"type":"text_delta","text":"World"}}`
	chunk, err := c.unmarshalStreamChunk([]byte(data))
	if err != nil {
		t.Fatalf("unmarshal chunk: %v", err)
	}
	if chunk.Delta != "World" {
		t.Errorf("delta = %s", chunk.Delta)
	}
}

func TestParseErrorResponse_429(t *testing.T) {
	c := &Client{provider: &Provider{Name: "test"}}
	resp := &http.Response{
		StatusCode: 429,
		Body:       io.NopCloser(strings.NewReader("rate limited")),
	}
	err := c.parseErrorResponse(resp)
	if err == nil {
		t.Fatal("should return error")
	}
	if !strings.Contains(err.Error(), "rate") {
		t.Errorf("error should mention rate, got: %v", err)
	}
}
