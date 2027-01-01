package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// shouldStreamComplete reports whether Complete should request SSE streaming
// internally so local generations can be watched token-by-token and cancelled
// early on runaway repetition (#361).
func (c *Client) shouldStreamComplete() bool {
	return c != nil && c.provider != nil && c.provider.IsLocal &&
		serializerKindForFormat(c.provider.Format) == serializerOpenAICompatible
}

func isEventStreamResponse(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	return strings.HasPrefix(ct, "text/event-stream")
}

type openAISSEChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// readOpenAISSEToResponse consumes an OpenAI-compatible SSE stream into a single
// Response while watching for runaway periodic repetition. When repetition is
// detected, cancel is invoked immediately so the local server stops decoding.
func (c *Client) readOpenAISSEToResponse(ctx context.Context, cancel context.CancelFunc, body io.Reader, requestedModel string) (*Response, []byte, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var (
		respID         string
		respModel      string
		contentBuf     strings.Builder
		reasoningBuf   strings.Builder
		toolCalls      []ToolCall
		finishReason   string
		usage          Usage
		lastRawChunk   []byte
		timingsRaw     []byte
		guards         localStreamGuards
		repetitionHit  bool
		providerName   string
		onDelta        = core.TextDeltaCallbackFromCtx(ctx)
	)
	if c.provider != nil {
		providerName = c.provider.Name
	}

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return nil, lastRawChunk, core.WrapError(core.ErrNetwork, "stream cancelled", ctx.Err())
		default:
		}

		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}
		rawBytes := []byte(data)
		lastRawChunk = append(lastRawChunk[:0], rawBytes...)

		var chunk openAISSEChunk
		if err := json.Unmarshal(rawBytes, &chunk); err != nil {
			log.Warn().Err(err).Str("provider", providerName).Msg("failed to parse OpenAI SSE chunk")
			continue
		}
		if chunk.ID != "" {
			respID = chunk.ID
		}
		if chunk.Model != "" {
			respModel = chunk.Model
		}
		if chunk.Usage != nil {
			usage.InputTokens = chunk.Usage.PromptTokens
			usage.OutputTokens = chunk.Usage.CompletionTokens
		}
		if _, ok := ParseRuntimeTimings(rawBytes); ok {
			timingsRaw = append(timingsRaw[:0], rawBytes...)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		choice := chunk.Choices[0]
		if choice.Delta.Content != "" {
			contentBuf.WriteString(choice.Delta.Content)
			if m, hit := guards.Observe("content", choice.Delta.Content); hit {
				recordStreamRepetitionStopped(ctx, providerName, firstNonEmpty(requestedModel, respModel), "content", m, guards.totalByte)
				finishReason = FinishReasonRepetition
				repetitionHit = true
				cancel()
				break
			}
			if onDelta != nil && len(toolCalls) == 0 && !containsTextToolCallMarker(contentBuf.String()) {
				onDelta(choice.Delta.Content)
			}
		}
		if choice.Delta.ReasoningContent != "" {
			reasoningBuf.WriteString(choice.Delta.ReasoningContent)
			if m, hit := guards.Observe("reasoning", choice.Delta.ReasoningContent); hit {
				recordStreamRepetitionStopped(ctx, providerName, firstNonEmpty(requestedModel, respModel), "reasoning", m, guards.totalByte)
				finishReason = FinishReasonRepetition
				repetitionHit = true
				cancel()
				break
			}
		}
		for _, tcDelta := range choice.Delta.ToolCalls {
			idx := tcDelta.Index
			if idx < 0 {
				idx = len(toolCalls)
			}
			for len(toolCalls) <= idx {
				toolCalls = append(toolCalls, ToolCall{Type: "function"})
			}
			if tcDelta.ID != "" {
				toolCalls[idx].ID = tcDelta.ID
			}
			if tcDelta.Type != "" {
				toolCalls[idx].Type = tcDelta.Type
			}
			if tcDelta.Function.Name != "" {
				toolCalls[idx].Function.Name += tcDelta.Function.Name
			}
			if tcDelta.Function.Arguments != "" {
				toolCalls[idx].Function.Arguments += tcDelta.Function.Arguments
				if m, hit := guards.Observe("tool_args", tcDelta.Function.Arguments); hit {
					recordStreamRepetitionStopped(ctx, providerName, firstNonEmpty(requestedModel, respModel), "tool_args", m, guards.totalByte)
					finishReason = FinishReasonRepetition
					repetitionHit = true
					cancel()
					break
				}
			}
		}
		if repetitionHit {
			break
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			finishReason = normalizeFinishReason(c.provider.Format, *choice.FinishReason)
		}
	}

	if !repetitionHit {
		if err := scanner.Err(); err != nil {
			return nil, lastRawChunk, core.WrapError(core.ErrNetwork, "SSE stream read error", err)
		}
	}

	rawMeta := lastRawChunk
	if len(timingsRaw) > 0 {
		rawMeta = timingsRaw
	}
	timings, _ := ParseRuntimeTimings(rawMeta)

	resp := &Response{
		ID:                 respID,
		Model:              respModel,
		Content:            contentBuf.String(),
		ReasoningContent:   reasoningBuf.String(),
		ToolCalls:          toolCalls,
		FinishReason:       finishReason,
		Usage:              usage,
		DecodeTokensPerSec: timings.PredictedPerSecond,
		PrefillMs:          timings.PromptMs,
		PrefillTokens:      timings.PromptN,
	}

	// Preserve the same inline text tool-call recovery as unmarshalResponse when
	// the stream completed normally without repetition.
	if !repetitionHit && len(resp.ToolCalls) == 0 && containsTextToolCallMarker(resp.Content) {
		var shapes []string
		resp.ToolCalls, shapes = ParseToolCallsFromTextWithShapes(resp.Content)
		resp.ToolCallRecoveryShapes = shapes
		if len(resp.ToolCalls) > 0 {
			resp.Content = StripToolCallsFromText(resp.Content)
		} else {
			resp.Content = stripUnterminatedToolCall(resp.Content)
		}
	}

	if trimmed := strings.TrimSpace(requestedModel); trimmed != "" {
		resp.Model = trimmed
	}
	return resp, rawMeta, nil
}
