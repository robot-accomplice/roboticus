// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"encoding/json"
	"testing"
)

func TestMarshalAnthropic(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatAnthropic}}
	req := &Request{
		Model: "claude-3",
		Messages: []Message{
			{Role: "system", Content: "You are helpful."},
			{Role: "user", Content: "hello"},
		},
		MaxTokens: 200,
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if raw["system"] != "You are helpful." {
		t.Errorf("system = %v", raw["system"])
	}
	msgs := raw["messages"].([]any)
	if len(msgs) != 1 {
		t.Errorf("messages count = %d (system should be extracted)", len(msgs))
	}
}

func TestMarshalOllama_UsesOllamaToolMessageContract(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOllama}}
	temp := 0.7
	req := &Request{
		Model: "llama3",
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFuncDef{Name: "search", Parameters: json.RawMessage(`{"type":"object"}`)},
		}},
		Messages: []Message{
			{Role: "user", Content: "hello"},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID: "call_1", Type: "function",
				Function: ToolCallFunc{Name: "search", Arguments: `{"query":"hello"}`},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "done"},
		},
		Temperature: &temp,
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	_ = json.Unmarshal(data, &raw)
	if raw["temperature"].(float64) != 0.7 {
		t.Errorf("temperature = %v, want 0.7", raw["temperature"])
	}
	if _, hasOptions := raw["options"]; hasOptions {
		t.Error("should not have 'options' field — using OpenAI format")
	}
	msgs := raw["messages"].([]any)
	assistant := msgs[1].(map[string]any)
	toolCalls := assistant["tool_calls"].([]any)
	function := toolCalls[0].(map[string]any)["function"].(map[string]any)
	if _, ok := function["arguments"].(map[string]any); !ok {
		t.Fatalf("ollama tool call arguments = %T, want object", function["arguments"])
	}
	toolMsg := msgs[2].(map[string]any)
	if toolMsg["tool_name"] != "search" {
		t.Fatalf("tool_name = %v, want search", toolMsg["tool_name"])
	}
	if _, exists := toolMsg["tool_call_id"]; exists {
		t.Fatalf("tool_call_id should not be present for ollama tool messages: %v", toolMsg["tool_call_id"])
	}
}

func TestMarshalGoogle(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatGoogle}}
	req := &Request{
		Model:     "gemini-pro",
		Messages:  []Message{{Role: "user", Content: "hello"}, {Role: "assistant", Content: "hi"}},
		MaxTokens: 500,
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	_ = json.Unmarshal(data, &raw)
	contents := raw["contents"].([]any)
	if len(contents) != 2 {
		t.Errorf("contents count = %d, want 2", len(contents))
	}
	second := contents[1].(map[string]any)
	if second["role"] != "model" {
		t.Errorf("assistant role should be 'model', got %v", second["role"])
	}
}

func TestMarshalGoogle_SystemInstruction(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatGoogle}}
	req := &Request{
		Model: "gemini-pro",
		Messages: []Message{
			{Role: "system", Content: "You are helpful."},
			{Role: "system", Content: "Be concise."},
			{Role: "user", Content: "hello"},
		},
		MaxTokens: 500,
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	_ = json.Unmarshal(data, &raw)

	// System messages should be extracted to systemInstruction.
	si, ok := raw["systemInstruction"].(map[string]any)
	if !ok {
		t.Fatal("systemInstruction missing from payload")
	}
	parts := si["parts"].([]any)
	text := parts[0].(map[string]any)["text"].(string)
	if text != "You are helpful.\nBe concise." {
		t.Errorf("systemInstruction text = %q", text)
	}

	// Contents should not include system messages.
	contents := raw["contents"].([]any)
	if len(contents) != 1 {
		t.Errorf("contents count = %d, want 1 (system excluded)", len(contents))
	}
}

func TestMarshalGoogle_FunctionDeclarations(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatGoogle}}
	req := &Request{
		Model:    "gemini-pro",
		Messages: []Message{{Role: "user", Content: "hello"}},
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "get_weather",
				Description: "Get the weather",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"city":{"type":"string"}}}`),
			},
		}},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	_ = json.Unmarshal(data, &raw)

	tools, ok := raw["tools"].([]any)
	if !ok || len(tools) == 0 {
		t.Fatal("tools missing from payload")
	}
	toolObj := tools[0].(map[string]any)
	decls, ok := toolObj["functionDeclarations"].([]any)
	if !ok || len(decls) == 0 {
		t.Fatal("functionDeclarations missing")
	}
	decl := decls[0].(map[string]any)
	if decl["name"] != "get_weather" {
		t.Errorf("name = %v", decl["name"])
	}
	if decl["description"] != "Get the weather" {
		t.Errorf("description = %v", decl["description"])
	}
	if decl["parameters"] == nil {
		t.Error("parameters should be present")
	}
}
