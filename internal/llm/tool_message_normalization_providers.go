// Code organization: part of package llm, split from tool_message_normalization.go (~500-line cap).

package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

type textTranscriptMessageNormalizer struct{}

func (textTranscriptMessageNormalizer) Name() string { return "text_transcript_messages" }

func (textTranscriptMessageNormalizer) Qualifies(input ProviderMessageNormalizationInput) bool {
	switch input.Format {
	case FormatAnthropic, FormatGoogle:
		return true
	default:
		return false
	}
}

func (textTranscriptMessageNormalizer) Normalize(input ProviderMessageNormalizationInput) ([]map[string]any, ToolMessageNormalizationFidelity, error) {
	msgs := make([]map[string]any, 0, len(input.Messages))
	fidelity := ToolMessageExact
	downgradedToolCalls := make(map[string]string)
	for _, m := range input.Messages {
		msg := map[string]any{"role": m.Role}

		if m.ToolCallID != "" {
			var content string
			if toolName, downgraded := downgradedToolCalls[m.ToolCallID]; downgraded {
				content = historicalToolResultTranscript(toolName, m)
			} else {
				content = historicalToolResultTranscript(m.Name, m)
			}
			content, dropped := noteDroppedPerceivableMedia(content, m)
			msg["content"] = content
			msg["role"] = "assistant"
			msgs = append(msgs, msg)
			fidelity = repairedOrMediaDropped(fidelity, dropped)
			continue
		}
		if m.Role == "tool" {
			content, dropped := noteDroppedPerceivableMedia(historicalToolResultTranscript(m.Name, m), m)
			msg["role"] = "assistant"
			msg["content"] = content
			msgs = append(msgs, msg)
			fidelity = repairedOrMediaDropped(fidelity, dropped)
			continue
		}

		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					downgradedToolCalls[tc.ID] = tc.Function.Name
				}
			}
			msg["content"] = historicalToolCallTranscript(m)
			msgs = append(msgs, msg)
			fidelity = repairedOrMediaDropped(fidelity, false)
			continue
		}

		if m.Content != "" || len(m.ContentParts) > 0 {
			content, dropped := noteDroppedPerceivableMedia(textOnlyMessageContent(m), m)
			msg["content"] = content
			if dropped {
				fidelity = ToolMessageMediaDropped
			}
		}
		if m.Name != "" {
			msg["name"] = m.Name
		}
		msgs = append(msgs, msg)
	}
	return msgs, fidelity, nil
}

// noteDroppedPerceivableMedia appends an explicit, model-facing notice to a
// text-only transcript when the message it was built from carries image media
// this provider path cannot deliver. The captured frame or supplied image is
// absent from what the model receives, so without this the model is handed a
// bare summary of an image it was told it could see and describes a picture it
// never got. It reports whether it appended a notice so the caller downgrades
// fidelity to ToolMessageMediaDropped, making the loss visible in recorded state
// instead of silent.
func noteDroppedPerceivableMedia(content string, m Message) (string, bool) {
	media := PerceivableMediaParts(m.ContentParts)
	if len(media) == 0 {
		return content, false
	}
	refs := make([]string, 0, len(media))
	for _, part := range media {
		refs = append(refs, contentPartProjectionLine(part))
	}
	notice := fmt.Sprintf("[media not delivered: this model connection is text-only and cannot receive the %d attached image(s) (%s). They were captured or supplied but are NOT visible to you; do not describe their contents.]",
		len(media), strings.Join(refs, "; "))
	if strings.TrimSpace(content) == "" {
		return notice, true
	}
	return content + "\n" + notice, true
}

// repairedOrMediaDropped keeps the strongest downgrade seen so far: once any
// message in the batch dropped perceivable media, the whole normalization is
// reported as media_dropped rather than the milder repaired.
func repairedOrMediaDropped(current ToolMessageNormalizationFidelity, mediaDropped bool) ToolMessageNormalizationFidelity {
	if mediaDropped || current == ToolMessageMediaDropped {
		return ToolMessageMediaDropped
	}
	return ToolMessageRepaired
}

type ollamaMessageNormalizer struct{}

func (ollamaMessageNormalizer) Name() string { return "ollama_tool_messages" }

func (ollamaMessageNormalizer) Qualifies(input ProviderMessageNormalizationInput) bool {
	return input.Format == FormatOllama
}

func (ollamaMessageNormalizer) Normalize(input ProviderMessageNormalizationInput) ([]map[string]any, ToolMessageNormalizationFidelity, error) {
	msgs := make([]map[string]any, 0, len(input.Messages))
	fidelity := ToolMessageExact
	downgradedToolCalls := make(map[string]string)
	structuredToolCalls := make(map[string]struct{})
	for i, m := range input.Messages {
		msg := map[string]any{"role": m.Role}

		if m.ToolCallID != "" {
			if toolName, downgraded := downgradedToolCalls[m.ToolCallID]; downgraded {
				msg["role"] = "assistant"
				msg["content"] = historicalToolResultTranscript(toolName, m)
				msgs = append(msgs, msg)
				fidelity = ToolMessageRepaired
				continue
			}
			if _, structured := structuredToolCalls[m.ToolCallID]; !structured {
				msg["role"] = "assistant"
				msg["content"] = historicalToolResultTranscript(m.Name, m)
				msgs = append(msgs, msg)
				fidelity = ToolMessageRepaired
				continue
			}
			delete(structuredToolCalls, m.ToolCallID)
			// FormatOllama is sent to the OpenAI-compatible /v1/chat/completions
			// endpoint (client_url.go), whose tool-result message shape is
			// {role:"tool", tool_call_id, name, content} — NOT the ollama-native
			// {role:"tool", tool_name} shape, which that endpoint does not honor.
			msg["tool_call_id"] = m.ToolCallID
			msg["content"] = openAICompatibleMessageContent(m)
			if m.Name != "" {
				msg["name"] = m.Name
			}
			msgs = append(msgs, msg)
			continue
		}
		if m.Role == "tool" {
			msg["role"] = "assistant"
			msg["content"] = historicalToolResultTranscript(m.Name, m)
			msgs = append(msgs, msg)
			fidelity = ToolMessageRepaired
			continue
		}

		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			if input.DisableStructuredToolHistory || !assistantToolCallsImmediatelyPaired(input.Messages, i, m.ToolCalls) {
				for _, tc := range m.ToolCalls {
					if tc.ID == "" {
						continue
					}
					downgradedToolCalls[tc.ID] = tc.Function.Name
				}
				msg["content"] = historicalToolCallTranscript(m)
				msgs = append(msgs, msg)
				fidelity = ToolMessageRepaired
				continue
			}
			msg["content"] = m.Content
			toolCalls, transformed, err := ollamaToolCalls(m.ToolCalls)
			if err != nil {
				return nil, ToolMessageRepaired, err
			}
			if transformed {
				fidelity = ToolMessageRepaired
			}
			msg["tool_calls"] = toolCalls
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					structuredToolCalls[tc.ID] = struct{}{}
				}
			}
			msgs = append(msgs, msg)
			continue
		}

		if m.Content != "" || len(m.ContentParts) > 0 {
			msg["content"] = textOnlyMessageContent(m)
		}
		if len(m.ToolCalls) > 0 {
			msg["role"] = "assistant"
			msg["content"] = historicalToolCallTranscript(m)
			fidelity = ToolMessageRepaired
			msgs = append(msgs, msg)
			continue
		}
		if m.Name != "" {
			msg["name"] = m.Name
		}
		msgs = append(msgs, msg)
	}
	return msgs, fidelity, nil
}

func openAICompatibleToolCalls(toolCalls []ToolCall) []map[string]any {
	out := make([]map[string]any, 0, len(toolCalls))
	for _, tc := range toolCalls {
		toolCall := map[string]any{
			"id":   tc.ID,
			"type": defaultToolCallType(tc.Type),
			"function": map[string]any{
				"name":      tc.Function.Name,
				"arguments": tc.Function.Arguments,
			},
		}
		out = append(out, toolCall)
	}
	return out
}

// ollamaToolCalls serializes replayed assistant tool_calls for FormatOllama.
// FormatOllama is sent to the OpenAI-compatible /v1/chat/completions endpoint
// (see client_url.go), whose schema requires function.arguments to be a JSON
// STRING; emitting a JSON object (native ollama /api/chat shape) produces an
// HTTP 400 ("cannot unmarshal object into ... arguments of type string"). We
// keep the ollama-specific validation that arguments are well-formed JSON, then
// emit them as a normalized string.
func ollamaToolCalls(toolCalls []ToolCall) ([]map[string]any, bool, error) {
	out := make([]map[string]any, 0, len(toolCalls))
	transformed := false
	for i, tc := range toolCalls {
		args, err := ollamaArgumentsPayload(tc.Function.Arguments)
		if err != nil {
			return nil, transformed, fmt.Errorf("ollama tool call %q arguments were not valid structured json: %w", tc.Function.Name, err)
		}
		toolCall := map[string]any{
			"type": defaultToolCallType(tc.Type),
			"function": map[string]any{
				"index":     i,
				"name":      tc.Function.Name,
				"arguments": args,
			},
		}
		if tc.ID != "" {
			toolCall["id"] = tc.ID
		}
		out = append(out, toolCall)
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			transformed = true
		}
	}
	return out, transformed, nil
}

// ollamaArgumentsPayload validates that the stored arguments are well-formed
// JSON, then returns them as a compact JSON STRING for the OpenAI-compatible
// endpoint. Empty arguments normalize to "{}".
func ollamaArgumentsPayload(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}", nil
	}
	var payload any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", err
	}
	compact, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(compact), nil
}

func defaultToolCallType(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "function"
	}
	return raw
}
