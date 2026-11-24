// Code organization: part of package llm, split from tool_message_normalization.go (~500-line cap).

package llm

import (
	"kopos/internal/textutil"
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
	lastTranscript := -1
	for i, m := range input.Messages {
		msg := map[string]any{"role": m.Role}

		if m.ToolCallID != "" {
			if toolName, downgraded := downgradedToolCalls[m.ToolCallID]; downgraded {
				msgs = appendReplayTranscript(msgs, &lastTranscript, historicalToolResultTranscript(toolName, m))
				fidelity = ToolMessageRepaired
				continue
			}
			if _, structured := structuredToolCalls[m.ToolCallID]; !structured {
				msgs = appendReplayTranscript(msgs, &lastTranscript, historicalToolResultTranscript(m.Name, m))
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
			msgs = appendReplayTranscript(msgs, &lastTranscript, historicalToolResultTranscript(m.Name, m))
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
				msgs = appendReplayTranscript(msgs, &lastTranscript, historicalToolCallTranscript(m))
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
			msgs = appendReplayTranscript(msgs, &lastTranscript, historicalToolCallTranscript(m))
			fidelity = ToolMessageRepaired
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

// The two line forms of a replay transcript. They are constants because
// IsProviderReplayTranscript must recognise exactly what this file writes. A literal here and a
// different literal there is how a recogniser silently stops matching.
const (
	replayContentLinePrefix  = "Assistant content: "
	replayToolCallLinePrefix = "Assistant requested tool "
)

func historicalToolCallTranscript(m Message) string {
	parts := make([]string, 0, len(m.ToolCalls)+1)
	if strings.TrimSpace(m.Content) != "" {
		parts = append(parts, replayContentLinePrefix+compactProviderReplayText(m.Content))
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
		parts = append(parts, replayToolCallLinePrefix+name+" with arguments "+args+".")
	}
	return strings.Join(parts, "\n")
}

// IsProviderReplayTranscript reports whether s is the tool-history transcript that
// historicalToolCallTranscript synthesises above, and not an answer to the user.
//
// WHY THIS EXISTS. The transcript enters the model's context as an assistant message, and the
// model imitates the format it sees. Turn 054fe3b7 shipped
// "Assistant content: [assistant message]\nAssistant requested tool browser_read_page with
// arguments {}." to a user who asked for a job title. The terminal answer judge used to catch
// that, at the price of a model call on every turn. It needs no model: this engine writes the
// grammar, so this engine can recognise it.
//
// Every non-blank line must match and there must be at least one. A real answer that mentions a
// tool call does not consist ONLY of these lines.
func IsProviderReplayTranscript(s string) bool {
	matched := 0
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, replayContentLinePrefix) && !strings.HasPrefix(line, replayToolCallLinePrefix) {
			return false
		}
		matched++
	}
	return matched > 0
}

// appendReplayTranscript appends a downgraded tool-history line as an assistant message, or
// merges it into the previous one when that one is also a replay transcript. One message per
// call and per result gave N+1 consecutive assistant messages, and llama.cpp rejects a request
// that ends in two or more (arnold turn 913c3b0f: 162 of them, 400). The role stays assistant:
// a tool result must not gain user authority. Only transcript merges into transcript; a real
// assistant or user message is never changed.
func appendReplayTranscript(msgs []map[string]any, lastTranscript *int, content string) []map[string]any {
	if *lastTranscript >= 0 && *lastTranscript == len(msgs)-1 {
		prev := msgs[*lastTranscript]
		prev["content"] = prev["content"].(string) + "\n" + content
		return msgs
	}
	msgs = append(msgs, map[string]any{"role": "assistant", "content": content})
	*lastTranscript = len(msgs) - 1
	return msgs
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
