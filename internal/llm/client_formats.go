package llm

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"roboticus/internal/core"
)

// marshalRequest translates the provider-agnostic Request into the provider's wire format.
func (c *Client) marshalRequest(req *Request) ([]byte, error) {
	prepared, err := c.prepareRequest(req, req.Stream)
	if err != nil {
		return nil, err
	}
	return prepared.body, nil
}

func (c *Client) marshalOpenAICompatibleWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	payload := map[string]any{
		"model":    req.Model,
		"messages": msgs,
		"stream":   req.Stream,
	}
	if req.MaxTokens > 0 {
		payload["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if len(req.Tools) > 0 {
		tools, err := normalizeOpenAICompatibleToolDefs(req.Tools)
		if err != nil {
			return nil, core.WrapError(core.ErrLLM, "provider tool schema normalization failed", err)
		}
		payload["tools"] = tools
		payload["tool_choice"] = c.openAICompatibleToolChoice(req.ToolChoice)
	}
	if len(req.Stop) > 0 {
		payload["stop"] = req.Stop
	}
	return json.Marshal(payload)
}

func (c *Client) marshalAnthropic(req *Request) ([]byte, error) {
	meta := c.normalizeProviderMessages(req)
	if meta.Disposition == ToolMessageTransformFailed || meta.Disposition == ToolMessageNoQualifiedTransformer {
		return nil, core.NewError(core.ErrLLM, fmt.Sprintf("provider message normalization failed: %s", meta.Reason))
	}
	return c.marshalAnthropicWithMessages(req, meta.Messages)
}

func (c *Client) marshalAnthropicWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	var system string
	var messages []map[string]any
	for _, m := range msgs {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		if role == "system" {
			system = content
			continue
		}
		messages = append(messages, map[string]any{"role": role, "content": content})
	}

	payload := map[string]any{
		"model":      req.Model,
		"messages":   messages,
		"max_tokens": max(req.MaxTokens, 4096),
		"stream":     req.Stream,
	}
	if system != "" {
		payload["system"] = system
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if len(req.Tools) > 0 {
		var tools []map[string]any
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"name":         t.Function.Name,
				"description":  t.Function.Description,
				"input_schema": json.RawMessage(t.Function.Parameters),
			})
		}
		payload["tools"] = tools
	}
	return json.Marshal(payload)
}

func (c *Client) marshalGoogleWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	var systemParts []string
	var contents []map[string]any
	for _, m := range msgs {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		if role == "system" {
			systemParts = append(systemParts, content)
			continue
		}
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]any{{"text": content}},
		})
	}
	payload := map[string]any{"contents": contents}
	if len(systemParts) > 0 {
		payload["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": strings.Join(systemParts, "\n")}},
		}
	}
	if req.MaxTokens > 0 {
		payload["generationConfig"] = map[string]any{"maxOutputTokens": req.MaxTokens}
	}
	if len(req.Tools) > 0 {
		var funcDecls []map[string]any
		for _, t := range req.Tools {
			decl := map[string]any{
				"name":        t.Function.Name,
				"description": t.Function.Description,
			}
			if len(t.Function.Parameters) > 0 {
				var params any
				if err := json.Unmarshal(t.Function.Parameters, &params); err == nil {
					decl["parameters"] = params
				}
			}
			funcDecls = append(funcDecls, decl)
		}
		payload["tools"] = []map[string]any{{"functionDeclarations": funcDecls}}
	}
	return json.Marshal(payload)
}

// unmarshalResponse translates the provider's response into our canonical Response.
func (c *Client) unmarshalResponse(body io.Reader) (*Response, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, core.WrapError(core.ErrNetwork, "failed to read response", err)
	}

	var resp *Response
	switch c.provider.Format {
	case FormatAnthropic:
		resp, err = c.unmarshalAnthropicResponse(data)
	case FormatGoogle:
		resp, err = c.unmarshalGoogleResponse(data)
	case FormatOpenAIResponses:
		resp, err = c.unmarshalOpenAIResponsesResponse(data)
	default:
		resp, err = c.unmarshalOpenAIResponse(data)
	}
	if err != nil {
		return nil, err
	}

	// Fallback: if no structured tool calls found but content contains
	// tool-call markers, parse them from text (Rust: parse_tool_calls).
	if len(resp.ToolCalls) == 0 && containsTextToolCallMarker(resp.Content) {
		resp.ToolCalls = ParseToolCallsFromText(resp.Content)
		if len(resp.ToolCalls) > 0 {
			resp.Content = StripToolCallsFromText(resp.Content)
		}
	}

	return resp, nil
}

func (c *Client) unmarshalOpenAIResponse(data []byte) (*Response, error) {
	var raw struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content          string     `json:"content"`
				ReasoningContent string     `json:"reasoning_content"`
				ToolCalls        []ToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, core.WrapError(core.ErrLLM, "failed to parse OpenAI response", err)
	}
	if len(raw.Choices) == 0 {
		return nil, core.NewError(core.ErrLLM, "empty choices in OpenAI response")
	}
	return &Response{
		ID:               raw.ID,
		Model:            raw.Model,
		Content:          raw.Choices[0].Message.Content,
		ReasoningContent: raw.Choices[0].Message.ReasoningContent,
		ToolCalls:        raw.Choices[0].Message.ToolCalls,
		FinishReason:     raw.Choices[0].FinishReason,
		Usage:            Usage{InputTokens: raw.Usage.PromptTokens, OutputTokens: raw.Usage.CompletionTokens},
	}, nil
}

func (c *Client) unmarshalAnthropicResponse(data []byte) (*Response, error) {
	var raw struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text,omitempty"`
			ID    string          `json:"id,omitempty"`
			Name  string          `json:"name,omitempty"`
			Input json.RawMessage `json:"input,omitempty"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, core.WrapError(core.ErrLLM, "failed to parse Anthropic response", err)
	}
	var content string
	var toolCalls []ToolCall
	for _, block := range raw.Content {
		switch block.Type {
		case "text":
			content += block.Text
		case "tool_use":
			// Anthropic tool_use blocks → ToolCall structs.
			tc := ToolCall{
				ID:   block.ID,
				Type: "function",
				Function: ToolCallFunc{
					Name:      block.Name,
					Arguments: string(block.Input),
				},
			}
			toolCalls = append(toolCalls, tc)
		}
	}
	return &Response{
		ID:           raw.ID,
		Model:        raw.Model,
		Content:      content,
		ToolCalls:    toolCalls,
		FinishReason: raw.StopReason,
		Usage:        Usage{InputTokens: raw.Usage.InputTokens, OutputTokens: raw.Usage.OutputTokens},
	}, nil
}

func (c *Client) unmarshalGoogleResponse(data []byte) (*Response, error) {
	var raw struct {
		ModelVersion string `json:"modelVersion"`
		Model        string `json:"model"`
		Candidates   []struct {
			Content struct {
				Parts []struct {
					Text         string `json:"text,omitempty"`
					FunctionCall *struct {
						Name string          `json:"name"`
						Args json.RawMessage `json:"args"`
					} `json:"functionCall,omitempty"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, core.WrapError(core.ErrLLM, "failed to parse Google response", err)
	}
	if len(raw.Candidates) == 0 {
		return nil, core.NewError(core.ErrLLM, "empty candidates in Google response")
	}
	var content string
	var toolCalls []ToolCall
	for _, part := range raw.Candidates[0].Content.Parts {
		if part.Text != "" {
			content += part.Text
		}
		if part.FunctionCall != nil {
			tc := ToolCall{
				ID:   fmt.Sprintf("call_%s_%d", part.FunctionCall.Name, len(toolCalls)),
				Type: "function",
				Function: ToolCallFunc{
					Name:      part.FunctionCall.Name,
					Arguments: string(part.FunctionCall.Args),
				},
			}
			toolCalls = append(toolCalls, tc)
		}
	}
	model := raw.ModelVersion
	if model == "" {
		model = raw.Model
	}
	return &Response{
		Model:        model,
		Content:      content,
		ToolCalls:    toolCalls,
		FinishReason: raw.Candidates[0].FinishReason,
		Usage: Usage{
			InputTokens:  raw.UsageMetadata.PromptTokenCount,
			OutputTokens: raw.UsageMetadata.CandidatesTokenCount,
		},
	}, nil
}

// unmarshalStreamChunk parses a single SSE data line into a StreamChunk.
func (c *Client) unmarshalStreamChunk(data []byte) (*StreamChunk, error) {
	switch c.provider.Format {
	case FormatAnthropic:
		return c.unmarshalAnthropicChunk(data)
	case FormatGoogle:
		return c.unmarshalGoogleChunk(data)
	default:
		return c.unmarshalOpenAIChunk(data)
	}
}

func (c *Client) unmarshalGoogleChunk(data []byte) (*StreamChunk, error) {
	resp, err := c.unmarshalGoogleResponse(data)
	if err != nil {
		return nil, err
	}
	return &StreamChunk{
		Delta:        resp.Content,
		ToolCalls:    resp.ToolCalls,
		FinishReason: resp.FinishReason,
		Usage:        &resp.Usage,
	}, nil
}

func (c *Client) unmarshalOpenAIChunk(data []byte) (*StreamChunk, error) {
	var raw struct {
		Choices []struct {
			Delta struct {
				Content   string     `json:"content"`
				ToolCalls []ToolCall `json:"tool_calls"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	chunk := &StreamChunk{}
	if len(raw.Choices) > 0 {
		chunk.Delta = raw.Choices[0].Delta.Content
		chunk.ToolCalls = raw.Choices[0].Delta.ToolCalls
		if raw.Choices[0].FinishReason != nil {
			chunk.FinishReason = *raw.Choices[0].FinishReason
		}
	}
	if raw.Usage != nil {
		chunk.Usage = &Usage{
			InputTokens:  raw.Usage.PromptTokens,
			OutputTokens: raw.Usage.CompletionTokens,
		}
	}
	return chunk, nil
}

func (c *Client) unmarshalAnthropicChunk(data []byte) (*StreamChunk, error) {
	var raw struct {
		Type  string `json:"type"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
		Usage *struct {
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	chunk := &StreamChunk{}
	if raw.Type == "content_block_delta" {
		chunk.Delta = raw.Delta.Text
	}
	if raw.Type == "message_stop" {
		chunk.FinishReason = "end_turn"
	}
	if raw.Usage != nil {
		chunk.Usage = &Usage{OutputTokens: raw.Usage.OutputTokens}
	}
	return chunk, nil
}

func (c *Client) marshalOpenAIResponsesWithMessages(req *Request, msgs []map[string]any) ([]byte, error) {
	input := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		item := map[string]any{
			"role":    m["role"],
			"content": openAIResponsesContent(m["content"]),
		}
		input = append(input, item)
	}

	payload := map[string]any{
		"model": req.Model,
		"input": input,
	}
	if req.MaxTokens > 0 {
		payload["max_output_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if len(req.Tools) > 0 {
		tools, err := normalizeOpenAICompatibleToolDefs(req.Tools)
		if err != nil {
			return nil, core.WrapError(core.ErrLLM, "provider tool schema normalization failed", err)
		}
		payload["tools"] = tools
		payload["tool_choice"] = c.openAICompatibleToolChoice(req.ToolChoice)
	}
	if req.Stream {
		payload["stream"] = true
	}
	return json.Marshal(payload)
}

func (c *Client) openAICompatibleToolChoice(choice ToolChoice) string {
	switch choice {
	case ToolChoiceRequired:
		if c.provider != nil && (c.provider.Format == FormatOllama || c.provider.Behavior.RejectRequiredToolChoice) {
			return string(ToolChoiceAuto)
		}
		return string(ToolChoiceRequired)
	default:
		return string(ToolChoiceAuto)
	}
}

func openAIResponsesContent(content any) any {
	parts, ok := content.([]map[string]any)
	if !ok {
		return content
	}
	out := make([]map[string]any, 0, len(parts))
	for _, part := range parts {
		switch part["type"] {
		case "text":
			out = append(out, map[string]any{"type": "input_text", "text": part["text"]})
		case "image_url":
			if image, ok := part["image_url"].(map[string]any); ok {
				item := map[string]any{"type": "input_image", "image_url": image["url"]}
				if detail, ok := image["detail"].(string); ok && detail != "" {
					item["detail"] = detail
				}
				out = append(out, item)
			}
		default:
			out = append(out, part)
		}
	}
	return out
}

// unmarshalOpenAIResponsesResponse parses an OpenAI Responses API response.
func (c *Client) unmarshalOpenAIResponsesResponse(data []byte) (*Response, error) {
	var raw struct {
		ID     string `json:"id"`
		Model  string `json:"model"`
		Status string `json:"status"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content,omitempty"`
		} `json:"output"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, core.WrapError(core.ErrLLM, "failed to parse OpenAI Responses response", err)
	}

	var content string
	for _, out := range raw.Output {
		if out.Type == "message" {
			for _, c := range out.Content {
				if c.Type == "output_text" {
					content += c.Text
				}
			}
		}
	}

	finishReason := "stop"
	if raw.Status == "incomplete" {
		finishReason = "length"
	}

	return &Response{
		ID:           raw.ID,
		Model:        raw.Model,
		Content:      content,
		FinishReason: finishReason,
		Usage: Usage{
			InputTokens:  raw.Usage.InputTokens,
			OutputTokens: raw.Usage.OutputTokens,
		},
	}, nil
}

// parseErrorResponse reads an error body and returns a categorized error.
func (c *Client) parseErrorResponse(resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	return c.parseErrorResponseBody(resp.StatusCode, body)
}

func (c *Client) parseErrorResponseBody(statusCode int, body []byte) error {
	bodyStr := string(body)
	msg := fmt.Sprintf("provider %s: %s", c.provider.Name, bodyStr)

	// Some providers (e.g. Moonshot) return 429 for billing/quota exhaustion
	// instead of 402. Detect these by inspecting the error body.
	isBillingError := statusCode == 402 ||
		strings.Contains(bodyStr, "credit exhausted") ||
		strings.Contains(bodyStr, "credits exhausted") ||
		strings.Contains(bodyStr, "insufficient balance") ||
		strings.Contains(bodyStr, "insufficient_quota") ||
		strings.Contains(bodyStr, "exceeded_current_quota") ||
		strings.Contains(bodyStr, "exceeded quota") ||
		strings.Contains(bodyStr, "current quota") ||
		strings.Contains(bodyStr, "no tokens left") ||
		strings.Contains(bodyStr, "account_suspended") ||
		strings.Contains(bodyStr, "billing")

	// Context-window overflow: providers reject these (usually 400) with a
	// distinctive body. Classify into ErrContextCapacity so the user-facing
	// failure presenter can attribute the failure to its actual source rather
	// than a generic LLM error.
	lowerBody := strings.ToLower(bodyStr)
	isContextCapacityError := strings.Contains(lowerBody, "context length") ||
		strings.Contains(lowerBody, "context window") ||
		strings.Contains(lowerBody, "context_length_exceeded") ||
		strings.Contains(lowerBody, "maximum context") ||
		strings.Contains(lowerBody, "too many tokens") ||
		strings.Contains(lowerBody, "reduce the length")

	switch {
	case isBillingError:
		return core.NewError(core.ErrCreditExhausted, msg)
	case statusCode == 429:
		return core.NewError(core.ErrRateLimited, msg)
	case statusCode == 401 || statusCode == 403:
		return core.NewError(core.ErrUnauthorized, msg)
	case isContextCapacityError:
		return core.NewError(core.ErrContextCapacity, msg)
	default:
		return core.NewError(core.ErrLLM,
			fmt.Sprintf("provider %s returned %d: %s", c.provider.Name, statusCode, bodyStr))
	}
}
