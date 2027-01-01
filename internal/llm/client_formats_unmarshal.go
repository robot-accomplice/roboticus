// Code organization: part of package llm, split from client_formats.go (~500-line cap).

package llm

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"roboticus/internal/core"

	"github.com/rs/zerolog/log"
)

// unmarshalResponse parses a provider response body. requestedModel is the
// catalog name this client asked for; it is authoritative over the model name
// the server echoes back. Local llama.cpp servers echo the on-disk gguf path,
// which then leaked into every log line and route string as
// "local-qwen//Users/.../embedder/gemma-4-12b-it-qat-q4_0.gguf". The catalog
// name is the only name the rest of the system knows, so normalize here, at
// the single point every response format converges on, rather than in each of
// the three format decoders.
func (c *Client) unmarshalResponse(body io.Reader, requestedModel string) (*Response, error) {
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
		var shapes []string
		resp.ToolCalls, shapes = ParseToolCallsFromTextWithShapes(resp.Content)
		resp.ToolCallRecoveryShapes = shapes
		if len(resp.ToolCalls) > 0 {
			resp.Content = StripToolCallsFromText(resp.Content)
			// RCA instrumentation (Rule 14): the text-fallback path is a lower-trust
			// recovery surface (calls can originate in echoed content). Record every
			// recovery so the accepted residual is observable in production, not silent.
			names := make([]string, 0, len(resp.ToolCalls))
			for _, tc := range resp.ToolCalls {
				names = append(names, tc.Function.Name)
			}
			log.Info().
				Strs("recovered_tools", names).
				Strs("recovery_shapes", shapes).
				Int("count", len(resp.ToolCalls)).
				Str("category", "tool_call_recovery").
				Msg("recovered inline tool call(s) from assistant text (native channel empty)")
		} else {
			// Markers present but nothing recovered: the provenance gate redacted a
			// quoted/attributed (display) call, or the markup was malformed. This is
			// the security-relevant signal — a potential echoed injection refused —
			// so record it rather than dropping it silently.
			log.Warn().
				Str("category", "tool_call_recovery_blocked").
				Msg("inline tool-call markers present but none recovered (quoted/attributed display or malformed); not executed")
			resp.Content = stripUnterminatedToolCall(resp.Content)
		}
	}

	if trimmed := strings.TrimSpace(requestedModel); trimmed != "" {
		resp.Model = trimmed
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
	// The runtime's own prefill/decode split, parsed through the single extractor so the
	// response, the diagnostic event and the benchmark all report the same numbers.
	timings, _ := ParseRuntimeTimings(data)
	return &Response{
		ID:                 raw.ID,
		Model:              raw.Model,
		Content:            raw.Choices[0].Message.Content,
		ReasoningContent:   raw.Choices[0].Message.ReasoningContent,
		ToolCalls:          raw.Choices[0].Message.ToolCalls,
		FinishReason:       normalizeFinishReason(c.provider.Format, raw.Choices[0].FinishReason),
		Usage:              Usage{InputTokens: raw.Usage.PromptTokens, OutputTokens: raw.Usage.CompletionTokens},
		DecodeTokensPerSec: timings.PredictedPerSecond,
		PrefillMs:          timings.PromptMs,
		PrefillTokens:      timings.PromptN,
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
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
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
		FinishReason: normalizeFinishReason(FormatAnthropic, raw.StopReason),
		Usage: Usage{
			InputTokens:         raw.Usage.InputTokens,
			OutputTokens:        raw.Usage.OutputTokens,
			CacheCreationTokens: raw.Usage.CacheCreationInputTokens,
			CacheReadTokens:     raw.Usage.CacheReadInputTokens,
		},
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
		FinishReason: normalizeFinishReason(FormatGoogle, raw.Candidates[0].FinishReason),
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
		chunk.FinishReason = normalizeFinishReason(FormatAnthropic, "end_turn")
	}
	if raw.Usage != nil {
		chunk.Usage = &Usage{OutputTokens: raw.Usage.OutputTokens}
	}
	return chunk, nil
}
