// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"encoding/json"
	"strings"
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
	sysBlocks, ok := raw["system"].([]any)
	if !ok || len(sysBlocks) != 1 {
		t.Fatalf("system = %T (%v), want 1 cached text block", raw["system"], raw["system"])
	}
	block, ok := sysBlocks[0].(map[string]any)
	if !ok || block["type"] != "text" || block["text"] != "You are helpful." {
		t.Errorf("system[0] = %v, want text block \"You are helpful.\"", sysBlocks[0])
	}
	cc, ok := block["cache_control"].(map[string]any)
	if !ok || cc["type"] != "ephemeral" {
		t.Errorf("system[0].cache_control = %v, want ephemeral cache_control", block["cache_control"])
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
	// FormatOllama is sent to the OpenAI-compatible /v1/chat/completions
	// endpoint (client_url.go), which requires function.arguments as a JSON
	// STRING; an object here is rejected with HTTP 400.
	args, ok := function["arguments"].(string)
	if !ok {
		t.Fatalf("ollama tool call arguments = %T, want string", function["arguments"])
	}
	if !strings.Contains(args, `"query"`) || !strings.Contains(args, "hello") {
		t.Fatalf("ollama tool call arguments string = %q, want serialized object payload", args)
	}
	toolMsg := msgs[2].(map[string]any)
	// FormatOllama targets the OpenAI-compatible /v1/chat/completions endpoint
	// (client_url.go), whose tool-result shape is tool_call_id + name, NOT the
	// ollama-native tool_name field.
	// Assert CORRELATION, not a literal id. Tool-call ids are conformed to 9-char alphanumeric at
	// the provider boundary (Mistral's template rejects other shapes), so a fixture literal no
	// longer survives -- and never carried meaning anyway. What must hold is that the tool result
	// points at the assistant call it answers, which is the only thing an id means.
	assistantCallID, _ := toolCalls[0].(map[string]any)["id"].(string)
	if assistantCallID == "" {
		t.Fatal("assistant tool_call has no id")
	}
	if toolMsg["tool_call_id"] != assistantCallID {
		t.Fatalf("tool_call_id = %v, want it to match the assistant tool_call id %q",
			toolMsg["tool_call_id"], assistantCallID)
	}
	if toolMsg["name"] != "search" {
		t.Fatalf("name = %v, want search", toolMsg["name"])
	}
	if _, exists := toolMsg["tool_name"]; exists {
		t.Fatalf("native tool_name must not be present for the OpenAI-compatible endpoint: %v", toolMsg)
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

// marshalledArgumentsType returns the JSON kind of
// messages[assistantIdx].tool_calls[0].function.arguments in a marshalled
// request body: "string" if the field serialized as a JSON string (the shape
// the OpenAI-compatible /v1/chat/completions endpoint requires), or "object"
// if it serialized as a nested JSON object (native ollama /api/chat shape,
// rejected with HTTP 400 by the OpenAI-compatible endpoint that FormatOllama
// actually targets — see client_url.go).
func marshalledArgumentsType(t *testing.T, body []byte, assistantIdx int) string {
	t.Helper()
	var decoded struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if assistantIdx >= len(decoded.Messages) {
		t.Fatalf("assistant index %d out of range (%d messages)", assistantIdx, len(decoded.Messages))
	}
	var msg struct {
		ToolCalls []struct {
			Function struct {
				Arguments json.RawMessage `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal(decoded.Messages[assistantIdx], &msg); err != nil {
		t.Fatalf("unmarshal assistant message: %v", err)
	}
	if len(msg.ToolCalls) == 0 {
		t.Fatalf("assistant message had no tool_calls: %s", decoded.Messages[assistantIdx])
	}
	raw := strings.TrimSpace(string(msg.ToolCalls[0].Function.Arguments))
	switch {
	case strings.HasPrefix(raw, `"`):
		return "string"
	case strings.HasPrefix(raw, "{"):
		return "object"
	default:
		t.Fatalf("unexpected arguments JSON: %s", raw)
		return ""
	}
}

// RED-first (bug 1): an Ollama request whose history replays a prior assistant
// tool_call must serialize function.arguments as a JSON STRING, because
// FormatOllama is sent to the OpenAI-compatible endpoint (client_url.go), whose
// schema rejects object arguments with HTTP 400. Before the fix this is an
// object => RED.
func TestMarshalOllama_ReplayedToolCallArgumentsAreString(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOllama}}
	req := &Request{
		Model: "phi4",
		Tools: []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "search"}}},
		Messages: []Message{
			{Role: "user", Content: "Search the vault."},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: ToolCallFunc{
					Name:      "search",
					Arguments: `{"q":"x"}`,
				},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "found"},
		},
	}
	meta := c.normalizeProviderMessages(req)
	if meta.Disposition == ToolMessageTransformFailed || meta.Disposition == ToolMessageNoQualifiedTransformer {
		t.Fatalf("normalization failed: %s", meta.Reason)
	}
	body, err := c.marshalOpenAICompatibleWithMessages(req, meta.Messages)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got := marshalledArgumentsType(t, body, 1); got != "string" {
		t.Fatalf("ollama replayed tool_call arguments serialized as %q, want \"string\" (object args are rejected with HTTP 400 by the /v1/chat/completions endpoint)", got)
	}
}

// RED-first (bug 2, round-trip): an inbound ollama response carries object
// arguments, which ToolCallFunc.UnmarshalJSON stores as a string; re-sending
// that history outbound must produce string arguments (no object regression).
func TestMarshalOllama_RoundTripObjectArgumentsReSerializeAsString(t *testing.T) {
	var fn ToolCallFunc
	if err := json.Unmarshal([]byte(`{"name":"search","arguments":{"q":"x"}}`), &fn); err != nil {
		t.Fatalf("unmarshal inbound ollama tool call: %v", err)
	}
	if !strings.Contains(fn.Arguments, `"q"`) {
		t.Fatalf("inbound object arguments not captured as string: %q", fn.Arguments)
	}
	c := &Client{provider: &Provider{Format: FormatOllama}}
	req := &Request{
		Model: "phi4",
		Tools: []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "search"}}},
		Messages: []Message{
			{Role: "user", Content: "Search the vault."},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:       "call_1",
				Type:     "function",
				Function: fn,
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "found"},
		},
	}
	meta := c.normalizeProviderMessages(req)
	body, err := c.marshalOpenAICompatibleWithMessages(req, meta.Messages)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got := marshalledArgumentsType(t, body, 1); got != "string" {
		t.Fatalf("round-trip ollama arguments serialized as %q, want \"string\"", got)
	}
}

// Preserve (no regression): FormatOpenAI still serializes string arguments.
func TestMarshalOpenAI_ReplayedToolCallArgumentsAreString(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "gpt-x",
		Tools: []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "search"}}},
		Messages: []Message{
			{Role: "user", Content: "Search the vault."},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: ToolCallFunc{
					Name:      "search",
					Arguments: `{"q":"x"}`,
				},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "found"},
		},
	}
	meta := c.normalizeProviderMessages(req)
	body, err := c.marshalOpenAICompatibleWithMessages(req, meta.Messages)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got := marshalledArgumentsType(t, body, 1); got != "string" {
		t.Fatalf("openai arguments serialized as %q, want \"string\"", got)
	}
}

// cache_prompt (a llama.cpp KV-prefix reuse extension) must be sent ONLY to a LOCAL
// provider — it is the dominant responsiveness lever on the bundled host, but a cloud
// OpenAI-compatible API may reject an unknown field.
func TestMarshalOpenAICompatible_CachePromptLocalOnly(t *testing.T) {
	req := &Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}}

	local := &Client{provider: &Provider{Format: FormatOpenAI, IsLocal: true}}
	localBody, err := local.marshalOpenAICompatibleWithMessages(req, local.normalizeProviderMessages(req).Messages)
	if err != nil {
		t.Fatalf("local marshal: %v", err)
	}
	var localPayload map[string]any
	if err := json.Unmarshal(localBody, &localPayload); err != nil {
		t.Fatalf("unmarshal local: %v", err)
	}
	if cp, ok := localPayload["cache_prompt"]; !ok || cp != true {
		t.Errorf("local provider must send cache_prompt=true; got %v (present=%v)", cp, ok)
	}

	cloud := &Client{provider: &Provider{Format: FormatOpenAI, IsLocal: false}}
	cloudBody, err := cloud.marshalOpenAICompatibleWithMessages(req, cloud.normalizeProviderMessages(req).Messages)
	if err != nil {
		t.Fatalf("cloud marshal: %v", err)
	}
	var cloudPayload map[string]any
	if err := json.Unmarshal(cloudBody, &cloudPayload); err != nil {
		t.Fatalf("unmarshal cloud: %v", err)
	}
	if _, ok := cloudPayload["cache_prompt"]; ok {
		t.Errorf("cloud provider must NOT send cache_prompt (unknown-field rejection risk)")
	}
}

// B2: the tool-RESULT message uses the OpenAI-compatible shape (role "tool",
// tool_call_id + name, no native tool_name) because FormatOllama is sent to the
// /v1/chat/completions endpoint. The ollama normalizer is retained (not
// collapsed) because the assistant tool_calls path still genuinely diverges:
// ollamaToolCalls validates+compacts arguments to a string and adds
// function.index, which openAICompatibleToolCalls does not.
func TestMarshalOllama_ToolResultShapeIsOpenAICompat(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOllama,
		Messages: []Message{
			{Role: "user", Content: "Search the vault."},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: ToolCallFunc{
					Name:      "search",
					Arguments: `{"q":"x"}`,
				},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "found"},
		},
	})
	tool := result.Messages[2]
	if tool["role"] != "tool" {
		t.Fatalf("ollama tool result role = %v, want tool", tool["role"])
	}
	// Correlation, not a literal: ids are conformed at the provider boundary. This test is about the
	// tool-result SHAPE (tool_call_id + name, never native tool_name), which is unaffected.
	assistantCalls, _ := result.Messages[1]["tool_calls"].([]map[string]any)
	if len(assistantCalls) == 0 {
		t.Fatal("assistant message carries no tool_calls")
	}
	wantID, _ := assistantCalls[0]["id"].(string)
	if tool["tool_call_id"] != wantID || wantID == "" {
		t.Fatalf("ollama tool result tool_call_id = %v, want it to match the assistant call id %q",
			tool["tool_call_id"], wantID)
	}
	if tool["name"] != "search" {
		t.Fatalf("ollama tool result name = %v, want search", tool["name"])
	}
	if _, exists := tool["tool_name"]; exists {
		t.Fatalf("ollama tool result must not carry native tool_name: %v", tool)
	}
}
