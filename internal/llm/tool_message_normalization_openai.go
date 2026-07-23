// Code organization: part of package llm, split from tool_message_normalization.go (~500-line cap).

package llm

import (
	"roboticus/internal/textutil"
	"strings"
)

type openAICompatibleMessageNormalizer struct{}

func (openAICompatibleMessageNormalizer) Name() string { return "openai_compatible_messages" }

func (openAICompatibleMessageNormalizer) Qualifies(input ProviderMessageNormalizationInput) bool {
	switch input.Format {
	case FormatOpenAI, FormatOpenAIResponses:
		return true
	default:
		return false
	}
}

func (openAICompatibleMessageNormalizer) Normalize(input ProviderMessageNormalizationInput) ([]map[string]any, ToolMessageNormalizationFidelity, error) {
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
			if input.DisableStructuredToolHistory ||
				input.Behavior.RequireReasoningContentForToolCalls && m.ReasoningContent == "" ||
				!assistantToolCallsImmediatelyPaired(input.Messages, i, m.ToolCalls) {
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
			if m.ReasoningContent != "" {
				msg["reasoning_content"] = m.ReasoningContent
			}
			msg["tool_calls"] = openAICompatibleToolCalls(m.ToolCalls)
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					structuredToolCalls[tc.ID] = struct{}{}
				}
			}
			msgs = append(msgs, msg)
			continue
		}

		if m.Content != "" || len(m.ContentParts) > 0 {
			msg["content"] = openAICompatibleMessageContent(m)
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

func assistantToolCallsImmediatelyPaired(messages []Message, assistantIdx int, toolCalls []ToolCall) bool {
	if len(toolCalls) == 0 {
		return true
	}
	required := make(map[string]struct{}, len(toolCalls))
	for _, tc := range toolCalls {
		if strings.TrimSpace(tc.ID) == "" {
			return false
		}
		required[tc.ID] = struct{}{}
	}
	if len(required) != len(toolCalls) {
		return false
	}
	for offset := 1; offset <= len(toolCalls); offset++ {
		idx := assistantIdx + offset
		if idx >= len(messages) {
			return false
		}
		next := messages[idx]
		if next.Role != "tool" || strings.TrimSpace(next.ToolCallID) == "" {
			return false
		}
		if _, ok := required[next.ToolCallID]; !ok {
			return false
		}
		delete(required, next.ToolCallID)
	}
	return len(required) == 0
}

func historicalToolCallTranscript(m Message) string {
	parts := make([]string, 0, len(m.ToolCalls)+1)
	if strings.TrimSpace(m.Content) != "" {
		parts = append(parts, "Assistant content: "+compactProviderReplayText(m.Content))
	}
	for _, tc := range m.ToolCalls {
		name := strings.TrimSpace(tc.Function.Name)
		if name == "" {
			name = "unknown_tool"
		}
		args := compactProviderReplayText(tc.Function.Arguments)
		if args == "" {
			args = "{}"
		}
		parts = append(parts, "Assistant requested tool "+name+" with arguments "+args+".")
	}
	return strings.Join(parts, "\n")
}

func historicalToolResultTranscript(toolName string, m Message) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		name = strings.TrimSpace(m.Name)
	}
	if name == "" {
		name = "unknown_tool"
	}
	return "Tool result from " + name + ": " + compactProviderReplayText(m.Content)
}

func compactProviderReplayText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const maxProviderReplayText = 800
	if len(s) <= maxProviderReplayText {
		return s
	}
	return textutil.TruncateBytesWithSuffix(s, maxProviderReplayText, "...")
}

func openAICompatibleMessageContent(m Message) any {
	if len(m.ContentParts) == 0 {
		return m.Content
	}
	parts := make([]map[string]any, 0, len(m.ContentParts))
	for _, part := range m.ContentParts {
		switch part.Type {
		case ContentPartText:
			if strings.TrimSpace(part.Text) != "" {
				parts = append(parts, map[string]any{"type": "text", "text": part.Text})
			}
		case ContentPartImageURL:
			image := map[string]any{"url": part.URL}
			if part.Detail != "" {
				image["detail"] = part.Detail
			}
			parts = append(parts, map[string]any{"type": "image_url", "image_url": image})
		case ContentPartImageBase64:
			image := map[string]any{"url": "data:" + part.MediaType + ";base64," + part.Data}
			if part.Detail != "" {
				image["detail"] = part.Detail
			}
			parts = append(parts, map[string]any{"type": "image_url", "image_url": image})
		case ContentPartCameraFrame:
			if strings.TrimSpace(part.Data) != "" && strings.TrimSpace(part.MediaType) != "" {
				image := map[string]any{"url": "data:" + part.MediaType + ";base64," + part.Data}
				if part.Detail != "" {
					image["detail"] = part.Detail
				}
				parts = append(parts, map[string]any{"type": "image_url", "image_url": image})
				continue
			}
			projection := contentPartProjectionLine(part)
			if strings.TrimSpace(projection) != "" {
				parts = append(parts, map[string]any{"type": "text", "text": projection})
			}
		default:
			projection := contentPartProjectionLine(part)
			if strings.TrimSpace(projection) != "" {
				parts = append(parts, map[string]any{"type": "text", "text": projection})
			}
		}
	}
	if len(parts) == 0 {
		return m.Content
	}
	return parts
}

func textOnlyMessageContent(m Message) string {
	if len(m.ContentParts) == 0 {
		return m.Content
	}
	projection := ContentPartsTextProjection(m.ContentParts)
	if strings.TrimSpace(projection) == "" {
		return m.Content
	}
	return projection
}
