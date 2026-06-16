package llm

import (
	"encoding/json"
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
