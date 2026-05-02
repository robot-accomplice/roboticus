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
	switch c.provider.Format {
	case FormatAnthropic:
		return c.marshalAnthropic(req)
	case FormatGoogle:
		return c.marshalGoogle(req)
	case FormatOpenAIResponses:
		return c.marshalOpenAIResponses(req)
	case FormatOllama:
		return c.marshalOpenAICompatible(req, FormatOllama)
	default:
		return c.marshalOpenAICompatible(req, FormatOpenAI)
	}
}

func (c *Client) marshalOpenAI(req *Request) ([]byte, error) {
	return c.marshalOpenAICompatible(req, FormatOpenAI)
}

func (c *Client) marshalOpenAICompatible(req *Request, format APIFormat) ([]byte, error) {
	msgs, err := c.normalizeOpenAICompatibleMessages(format, req.Messages)
	if err != nil {
		return nil, err
	}
	return c.marshalOpenAICompatibleWithMessages(req, msgs)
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
		payload["tool_choice"] = "auto"
	}
	if len(req.Stop) > 0 {
		payload["stop"] = req.Stop
	}
	return json.Marshal(payload)
}

func (c *Client) normalizeOpenAICompatibleMessages(format APIFormat, messages []Message) ([]map[string]any, error) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format:   format,
		Behavior: c.provider.Behavior,
		Messages: messages,
	})
	if result.Disposition == ToolMessageTransformFailed || result.Disposition == ToolMessageNoQualifiedTransformer {
		return nil, core.NewError(core.ErrLLM, fmt.Sprintf("provider message normalization failed: %s", result.Reason))
	}
	return result.Messages, nil
}

func (c *Client) marshalAnthropic(req *Request) ([]byte, error) {
	var system string
	var messages []map[string]any
	for _, m := range req.Messages {
		if m.Role == "system" {
			system = m.Content
			continue
		}
		messages = append(messages, map[string]any{"role": m.Role, "content": m.Content})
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

func (c *Client) marshalGoogle(req *Request) ([]byte, error) {
	var systemParts []string
	var contents []map[string]any
	for _, m := range req.Messages {
		if m.Role == "system" {
			systemParts = append(systemParts, m.Content)
			continue
		}
		role := m.Role
		if role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]any{{"text": m.Content}},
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
	default:
		return c.unmarshalOpenAIChunk(data)
	}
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

// marshalOpenAIResponses formats a request for the OpenAI Responses API
// (POST /v1/responses), which uses an `input` field instead of `messages`.
func (c *Client) marshalOpenAIResponses(req *Request) ([]byte, error) {
	// Convert messages to the Responses API input format.
	var input []map[string]any
	for _, m := range req.Messages {
		item := map[string]any{
			"role":    m.Role,
			"content": m.Content,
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
		payload["tool_choice"] = "auto"
	}
	if req.Stream {
		payload["stream"] = true
	}
	return json.Marshal(payload)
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

	switch {
	case isBillingError:
		return core.NewError(core.ErrCreditExhausted, msg)
	case statusCode == 429:
		return core.NewError(core.ErrRateLimited, msg)
	case statusCode == 401 || statusCode == 403:
		return core.NewError(core.ErrUnauthorized, msg)
	default:
		return core.NewError(core.ErrLLM,
			fmt.Sprintf("provider %s returned %d: %s", c.provider.Name, statusCode, bodyStr))
	}
}
