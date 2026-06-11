package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMarshalOpenAI(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model:     "gpt-4",
		Messages:  []Message{{Role: "user", Content: "hello"}},
		MaxTokens: 100,
		Stream:    false,
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if raw["model"] != "gpt-4" {
		t.Errorf("model = %v", raw["model"])
	}
	if raw["max_tokens"].(float64) != 100 {
		t.Errorf("max_tokens = %v", raw["max_tokens"])
	}
}

func TestMarshalOpenAI_RequiredToolChoice(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model:      "gpt-4",
		Messages:   []Message{{Role: "user", Content: "lookup"}},
		ToolChoice: ToolChoiceRequired,
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "web_search",
				Description: "Search the web",
				Parameters:  []byte(`{"type":"object","properties":{}}`),
			},
		}},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if raw["tool_choice"] != string(ToolChoiceRequired) {
		t.Fatalf("tool_choice = %v, want %q", raw["tool_choice"], ToolChoiceRequired)
	}
}

func TestMarshalOllama_DegradesRequiredToolChoiceToAuto(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOllama}}
	req := &Request{
		Model:      "llama3",
		Messages:   []Message{{Role: "user", Content: "lookup"}},
		ToolChoice: ToolChoiceRequired,
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "web_search",
				Description: "Search the web",
				Parameters:  []byte(`{"type":"object","properties":{}}`),
			},
		}},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if raw["tool_choice"] != string(ToolChoiceAuto) {
		t.Fatalf("tool_choice = %v, want %q for ollama compatibility", raw["tool_choice"], ToolChoiceAuto)
	}
}

func TestMarshalOpenAI_DegradesRequiredToolChoiceWhenProviderRejectsIt(t *testing.T) {
	c := &Client{provider: &Provider{
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RejectRequiredToolChoice: true,
		},
	}}
	req := &Request{
		Model:      "deepseek-reasoner",
		Messages:   []Message{{Role: "user", Content: "lookup"}},
		ToolChoice: ToolChoiceRequired,
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "web_search",
				Description: "Search the web",
				Parameters:  []byte(`{"type":"object","properties":{}}`),
			},
		}},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if raw["tool_choice"] != string(ToolChoiceAuto) {
		t.Fatalf("tool_choice = %v, want %q for provider compatibility", raw["tool_choice"], ToolChoiceAuto)
	}
}

func TestMarshalOpenAI_PreservesCanonicalMultimodalParts(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "gpt-4o",
		Messages: []Message{{
			Role:    "user",
			Content: "review this image",
			ContentParts: []ContentPart{
				TextPart("review this image"),
				ImageURLPart("https://example.com/image.png"),
			},
		}},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw struct {
		Messages []struct {
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text,omitempty"`
				ImageURL *struct {
					URL    string `json:"url"`
					Detail string `json:"detail"`
				} `json:"image_url,omitempty"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(raw.Messages) != 1 || len(raw.Messages[0].Content) != 2 {
		t.Fatalf("content parts not preserved: %#v", raw.Messages)
	}
	if raw.Messages[0].Content[0].Type != "text" || raw.Messages[0].Content[0].Text != "review this image" {
		t.Fatalf("text part mismatch: %#v", raw.Messages[0].Content[0])
	}
	if raw.Messages[0].Content[1].ImageURL == nil || raw.Messages[0].Content[1].ImageURL.URL != "https://example.com/image.png" {
		t.Fatalf("image part mismatch: %#v", raw.Messages[0].Content[1])
	}
}

func TestMarshalOpenAI_ProjectsCameraFrameDataAsImage(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "gpt-4o",
		Messages: []Message{{
			Role:    "user",
			Content: "describe this camera frame",
			ContentParts: []ContentPart{
				TextPart("describe this camera frame"),
				{
					Type:      ContentPartCameraFrame,
					MediaType: MediaTypeImageJPEG,
					Data:      "YWJj",
					Consent:   ConsentGranted,
					Retention: RetentionEphemeral,
					Detail:    "320x240",
				},
			},
		}},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw struct {
		Messages []struct {
			Content []struct {
				Type     string `json:"type"`
				ImageURL *struct {
					URL    string `json:"url"`
					Detail string `json:"detail"`
				} `json:"image_url,omitempty"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(raw.Messages) != 1 || len(raw.Messages[0].Content) != 2 {
		t.Fatalf("content parts not preserved: %#v", raw.Messages)
	}
	image := raw.Messages[0].Content[1].ImageURL
	if image == nil {
		t.Fatalf("camera frame was not projected as provider image content: %#v", raw.Messages[0].Content[1])
	}
	if image.URL != "data:image/jpeg;base64,YWJj" {
		t.Fatalf("image URL = %q, want camera frame data URL", image.URL)
	}
	if image.Detail != "320x240" {
		t.Fatalf("image detail = %q, want dimensions", image.Detail)
	}
}

func TestPrepareRequest_ProviderRejectsUnsupportedImageContentBeforeDispatch(t *testing.T) {
	c := &Client{provider: &Provider{
		Name:   "deepseek",
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RejectImageContent: true,
		},
	}}
	req := &Request{
		Model: "deepseek-v4-flash",
		Messages: []Message{{
			Role: "user",
			ContentParts: []ContentPart{
				TextPart("describe this image"),
				ImageBase64Part(MediaTypeImageJPEG, "YWJj"),
			},
		}},
	}

	_, err := c.prepareRequest(req, false)
	if err == nil {
		t.Fatal("expected unsupported image content to fail before provider dispatch")
	}
	msg := err.Error()
	if !strings.Contains(msg, "provider deepseek does not support image content") {
		t.Fatalf("error = %q, want provider capability failure", msg)
	}
	if !strings.Contains(msg, "vision-capable route") {
		t.Fatalf("error = %q, want actionable vision route guidance", msg)
	}
}

func TestMarshalOpenAI_NormalizesTopLevelToolSchemaComposition(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "schedule this"}},
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "cron",
				Description: "Manage scheduled cron jobs",
				Parameters: json.RawMessage(`{
					"type": "object",
					"properties": {
						"action": {"type": "string", "enum": ["create", "list", "delete"]},
						"task": {"type": "string"}
					},
					"required": ["action"],
					"allOf": [{"if": {"properties": {"action": {"const": "create"}}}, "then": {"required": ["task"]}}],
					"anyOf": [],
					"oneOf": [],
					"not": {},
					"enum": []
				}`),
			},
		}},
	}

	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	params := openAIToolParametersFromPayload(t, data)

	for _, keyword := range []string{"allOf", "anyOf", "oneOf", "not", "enum"} {
		if _, ok := params[keyword]; ok {
			t.Fatalf("top-level %s should be removed from OpenAI-compatible tool schema: %#v", keyword, params)
		}
	}
	if params["type"] != "object" {
		t.Fatalf("type = %v, want object", params["type"])
	}
	action := params["properties"].(map[string]any)["action"].(map[string]any)
	if _, ok := action["enum"]; !ok {
		t.Fatalf("property-level enum should be preserved: %#v", action)
	}
}

func TestPrepareRequest_NormalizesOpenAICompatibleToolSchemasBeforeDispatch(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model:    "gpt-4o-mini",
		Messages: []Message{{Role: "user", Content: "schedule this"}},
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "cron",
				Description: "Manage scheduled cron jobs",
				Parameters: json.RawMessage(`{
					"type": "object",
					"properties": {
						"action": {"type": "string", "enum": ["create", "list", "delete"]}
					},
					"required": ["action"],
					"oneOf": [],
					"anyOf": [],
					"allOf": [],
					"enum": [],
					"not": {}
				}`),
			},
		}},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}
	params := openAIToolParametersFromPayload(t, prepared.body)
	for _, keyword := range []string{"allOf", "anyOf", "oneOf", "not", "enum"} {
		if _, ok := params[keyword]; ok {
			t.Fatalf("top-level %s should be removed before provider dispatch: %#v", keyword, params)
		}
	}
	action := params["properties"].(map[string]any)["action"].(map[string]any)
	if _, ok := action["enum"]; !ok {
		t.Fatalf("property-level enum should survive dispatch normalization: %#v", action)
	}
}

func TestMarshalOpenAIResponses_NormalizesTopLevelToolSchemaComposition(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAIResponses}}
	req := &Request{
		Model:    "gpt-4.1",
		Messages: []Message{{Role: "user", Content: "schedule this"}},
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFuncDef{
				Name:        "cron",
				Description: "Manage scheduled cron jobs",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["create","list"]}},"required":["action"],"allOf":[]}`),
			},
		}},
	}

	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	params := openAIToolParametersFromPayload(t, data)
	if _, ok := params["allOf"]; ok {
		t.Fatalf("top-level allOf should be removed from OpenAI Responses tool schema: %#v", params)
	}
	if params["type"] != "object" {
		t.Fatalf("type = %v, want object", params["type"])
	}
}

func openAIToolParametersFromPayload(t *testing.T, data []byte) map[string]any {
	t.Helper()

	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	tools, ok := raw["tools"].([]any)
	if !ok || len(tools) == 0 {
		t.Fatalf("tools missing from payload: %#v", raw)
	}
	firstTool := tools[0].(map[string]any)
	fn := firstTool["function"].(map[string]any)
	params := fn["parameters"].(map[string]any)
	return params
}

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
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)))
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
	resp2, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body2)))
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
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)))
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
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)))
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
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)))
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
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)))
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
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)))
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
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)))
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

// Regression: assistant messages with tool_calls must serialize "content" as empty string,
// not omit the field (which Go's omitempty does for empty strings).
// Before fix: providers rejected the second ReAct turn because tool_call_id couldn't
// correlate to the previous assistant message (malformed serialization).

func TestMarshalOpenAI_AssistantToolCallsContentPresent(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "gpt-4",
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFuncDef{Name: "search_memories", Parameters: json.RawMessage(`{"type":"object"}`)},
		}},
		Messages: []Message{
			{Role: "user", Content: "search for example"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{
				{ID: "call_123", Type: "function", Function: ToolCallFunc{Name: "search_memories", Arguments: `{"query":"example"}`}},
			}},
			{Role: "tool", Content: `{"results": []}`, ToolCallID: "call_123", Name: "search_memories"},
		},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	msgs := raw["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("message count = %d, want 3", len(msgs))
	}

	// Assistant message must have "content" field present (not omitted).
	assistantMsg := msgs[1].(map[string]any)
	if _, hasContent := assistantMsg["content"]; !hasContent {
		t.Error("assistant message with tool_calls must include 'content' field — regression: was omitted by omitempty")
	}
	// Content should be empty string, not null.
	content := assistantMsg["content"]
	if content != "" {
		t.Errorf("assistant content should be empty string, got %v", content)
	}

	// Must have tool_calls.
	if _, hasTC := assistantMsg["tool_calls"]; !hasTC {
		t.Error("assistant message should have tool_calls")
	}

	// Tool result message must have tool_call_id.
	toolMsg := msgs[2].(map[string]any)
	if toolMsg["tool_call_id"] != "call_123" {
		t.Errorf("tool_call_id = %v, want call_123", toolMsg["tool_call_id"])
	}
}

func TestMarshalOpenAI_AssistantToolCallsPreservesReasoningContent(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "deepseek-v4-pro",
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFuncDef{Name: "search", Parameters: json.RawMessage(`{"type":"object"}`)},
		}},
		Messages: []Message{
			{Role: "user", Content: "look this up"},
			{
				Role:             "assistant",
				Content:          "",
				ReasoningContent: "I need the tool result before finalizing.",
				ToolCalls: []ToolCall{{
					ID: "call_1", Type: "function",
					Function: ToolCallFunc{Name: "search", Arguments: `{"query":"metacritic"}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "result"},
		},
	}

	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	msgs := raw["messages"].([]any)
	assistantMsg := msgs[1].(map[string]any)
	if assistantMsg["reasoning_content"] != "I need the tool result before finalizing." {
		t.Fatalf("reasoning_content = %v", assistantMsg["reasoning_content"])
	}
	if assistantMsg["content"] != "" {
		t.Fatalf("assistant content = %v, want empty string", assistantMsg["content"])
	}
}

func TestPrepareRequest_OpenAICompatibleDowngradesStructuredToolHistoryWhenNoToolsSelected(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "deepseek-v4-flash",
		Messages: []Message{
			{Role: "user", Content: "review the repository"},
			{
				Role:    "assistant",
				Content: "",
				ToolCalls: []ToolCall{{
					ID: "call_1", Type: "function",
					Function: ToolCallFunc{Name: "list_directory", Arguments: `{"path":"."}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_1", Name: "list_directory", Content: "ARCHITECTURE.md"},
			{Role: "system", Content: "Your previous response was rejected by the empty_response guard: empty response. Please revise."},
		},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}
	if prepared.messageNormalization.Fidelity != ToolMessageRepaired {
		t.Fatalf("normalization fidelity = %q, want repaired", prepared.messageNormalization.Fidelity)
	}
	body := string(prepared.body)
	if strings.Contains(body, `"tool_calls"`) {
		t.Fatalf("tool_calls reached no-tool provider payload: %s", body)
	}
	if strings.Contains(body, `"tool_call_id"`) {
		t.Fatalf("tool_call_id reached no-tool provider payload: %s", body)
	}
	var raw map[string]any
	if err := json.Unmarshal(prepared.body, &raw); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	msgs := raw["messages"].([]any)
	if msgs[1].(map[string]any)["role"] != "assistant" {
		t.Fatalf("tool-call span should be assistant transcript: %v", msgs[1])
	}
	if msgs[2].(map[string]any)["role"] != "assistant" {
		t.Fatalf("tool result should be assistant transcript: %v", msgs[2])
	}
}

func TestMarshalOpenAI_ProviderProfileDowngradesHistoricalToolReplayMissingReasoningContent(t *testing.T) {
	c := &Client{provider: &Provider{
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RequireReasoningContentForToolCalls: true,
		},
	}}
	req := &Request{
		Model: "deepseek-v4-flash",
		Messages: []Message{
			{Role: "user", Content: "look this up"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{{
					ID: "call_old", Type: "function",
					Function: ToolCallFunc{Name: "search", Arguments: `{"query":"metacritic"}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_old", Name: "search", Content: "result"},
			{
				Role:             "assistant",
				ReasoningContent: "I need the current tool result.",
				ToolCalls: []ToolCall{{
					ID: "call_current", Type: "function",
					Function: ToolCallFunc{Name: "read_file", Arguments: `{"path":"note.md"}`},
				}},
			},
		},
	}

	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	msgs := raw["messages"].([]any)
	oldAssistant := msgs[1].(map[string]any)
	if _, hasToolCalls := oldAssistant["tool_calls"]; hasToolCalls {
		t.Fatalf("historical assistant should not replay structured tool_calls: %v", oldAssistant)
	}
	oldTool := msgs[2].(map[string]any)
	if oldTool["role"] == "tool" {
		t.Fatalf("historical tool message should be downgraded: %v", oldTool)
	}
	currentAssistant := msgs[3].(map[string]any)
	if _, hasReasoning := currentAssistant["reasoning_content"]; hasReasoning {
		t.Fatalf("unpaired current assistant should not keep reasoning_content: %v", currentAssistant)
	}
	if _, hasToolCalls := currentAssistant["tool_calls"]; hasToolCalls {
		t.Fatalf("unpaired current assistant should not keep structured tool_calls: %v", currentAssistant)
	}
	if got := currentAssistant["content"].(string); !strings.Contains(got, "Assistant requested tool read_file") {
		t.Fatalf("current assistant content = %q", got)
	}
}

func TestPrepareRequest_ProviderProfileDowngradesMissingReasoningContentBeforeDispatch(t *testing.T) {
	c := &Client{provider: &Provider{
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RequireReasoningContentForToolCalls: true,
		},
	}}
	req := &Request{
		Model: "deepseek-v4-flash",
		Messages: []Message{
			{Role: "user", Content: "look this up"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{{
					ID: "call_missing_reasoning", Type: "function",
					Function: ToolCallFunc{Name: "search", Arguments: `{"query":"metacritic"}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_missing_reasoning", Name: "search", Content: "result"},
		},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}
	if prepared.messageNormalization.Fidelity != ToolMessageRepaired {
		t.Fatalf("normalization fidelity = %q, want repaired", prepared.messageNormalization.Fidelity)
	}

	var raw map[string]any
	if err := json.Unmarshal(prepared.body, &raw); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	msgs := raw["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("message count = %d, want 3", len(msgs))
	}
	for _, item := range msgs {
		msg := item.(map[string]any)
		if msg["role"] == "tool" {
			t.Fatalf("missing-reasoning tool result should be downgraded before dispatch: %v", msg)
		}
		if _, hasToolCalls := msg["tool_calls"]; hasToolCalls {
			t.Fatalf("missing-reasoning assistant tool_calls should be downgraded before dispatch: %v", msg)
		}
		if _, hasReasoning := msg["reasoning_content"]; hasReasoning {
			t.Fatalf("downgraded transcript should not synthesize reasoning_content: %v", msg)
		}
	}
}

func TestPrepareRequest_OpenAICompatibleDowngradesExactGlobFilesOrphanSpanBeforeDispatch(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "kimi-k2.6",
		Messages: []Message{
			{Role: "user", Content: "review your memories and take a proactive action"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{
					{ID: "glob_files:2", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Vault/**/*.md"}`}},
					{ID: "glob_files:3", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Projects/**/*.md"}`}},
					{ID: "glob_files:4", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Research/**/*.md"}`}},
					{ID: "glob_files:5", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Reports/**/*.md"}`}},
					{ID: "glob_files:6", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Content/**/*.md"}`}},
				},
			},
			{Role: "assistant", Content: "I have filenames but not contents."},
		},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}
	if prepared.messageNormalization.Fidelity != ToolMessageRepaired {
		t.Fatalf("normalization fidelity = %q, want repaired", prepared.messageNormalization.Fidelity)
	}

	var raw map[string]any
	if err := json.Unmarshal(prepared.body, &raw); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	body := string(prepared.body)
	if strings.Contains(body, `"tool_calls"`) {
		t.Fatalf("orphaned glob_files tool_calls reached provider payload: %s", body)
	}
	if strings.Contains(body, `"tool_call_id"`) {
		t.Fatalf("orphaned glob_files tool_call_id reached provider payload: %s", body)
	}
	msgs := raw["messages"].([]any)
	orphanSpan := msgs[1].(map[string]any)
	if orphanSpan["role"] != "assistant" {
		t.Fatalf("orphan span role = %v, want assistant transcript", orphanSpan["role"])
	}
	if got := orphanSpan["content"].(string); !strings.Contains(got, "Assistant requested tool glob_files") {
		t.Fatalf("orphan span content = %q", got)
	}
	if got := strings.Count(orphanSpan["content"].(string), "Assistant requested tool glob_files"); got != 5 {
		t.Fatalf("downgraded transcript tool request count = %d, want 5: %q", got, orphanSpan["content"])
	}
}

func TestMarshalOpenAI_OrphanToolResultDowngradedBeforeDispatch(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "gpt-4",
		Messages: []Message{
			{Role: "tool", Content: "result data", ToolCallID: "call_abc", Name: "recall_memory"},
		},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var raw map[string]any
	_ = json.Unmarshal(data, &raw)
	msgs := raw["messages"].([]any)
	toolMsg := msgs[0].(map[string]any)

	if toolMsg["role"] != "assistant" {
		t.Errorf("role = %v", toolMsg["role"])
	}
	if _, hasToolCallID := toolMsg["tool_call_id"]; hasToolCallID {
		t.Errorf("tool_call_id = %v", toolMsg["tool_call_id"])
	}
	if got := toolMsg["content"].(string); !strings.Contains(got, "Tool result from recall_memory: result data") {
		t.Errorf("content = %v", toolMsg["content"])
	}
	if _, hasName := toolMsg["name"]; hasName {
		t.Errorf("name = %v", toolMsg["name"])
	}
}

func TestUnmarshalResponse_StripsParsedToolCallJSONFromContent(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	body := strings.NewReader(`{
		"id":"resp_1",
		"model":"gpt-4",
		"choices":[{
			"message":{
				"role":"assistant",
				"content":"I'll count the files.\n{\"tool_call\": {\"name\": \"bash\", \"params\": {\"command\": \"find . -type f | wc -l\"}}}\nThen I'll answer with just the number."
			},
			"finish_reason":"stop"
		}],
		"usage":{"prompt_tokens":10,"completion_tokens":5}
	}`)

	resp, err := c.unmarshalResponse(body)
	if err != nil {
		t.Fatalf("unmarshalResponse: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(resp.ToolCalls))
	}
	if strings.Contains(resp.Content, `"tool_call"`) {
		t.Fatalf("content still contains tool call JSON: %q", resp.Content)
	}
	if resp.Content != "I'll count the files.\nThen I'll answer with just the number." {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
}

func TestParseErrorResponse_401(t *testing.T) {
	c := &Client{provider: &Provider{Name: "test"}}
	resp := &http.Response{
		StatusCode: 401,
		Body:       io.NopCloser(strings.NewReader("unauthorized")),
	}
	err := c.parseErrorResponse(resp)
	if err == nil {
		t.Fatal("should return error")
	}
}
