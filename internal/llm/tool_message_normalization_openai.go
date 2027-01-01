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
	st := openAINormalizeState{
		msgs:                make([]map[string]any, 0, len(input.Messages)),
		fidelity:            ToolMessageExact,
		downgradedToolCalls: make(map[string]string),
		structuredToolCalls: make(map[string]struct{}),
		lastTranscript:      -1,
	}
	for i, m := range input.Messages {
		st.normalizeMessage(input, i, m)
	}
	return st.msgs, st.fidelity, nil
}

type openAINormalizeState struct {
	msgs                []map[string]any
	fidelity            ToolMessageNormalizationFidelity
	downgradedToolCalls map[string]string
	structuredToolCalls map[string]struct{}
	lastTranscript      int
}

func (s *openAINormalizeState) appendReplay(transcript string) {
	s.msgs = appendReplayTranscript(s.msgs, &s.lastTranscript, transcript)
	s.fidelity = ToolMessageRepaired
}

func (s *openAINormalizeState) normalizeMessage(input ProviderMessageNormalizationInput, idx int, m Message) {
	if m.ToolCallID != "" {
		s.normalizeToolResultMessage(m)
		return
	}
	if m.Role == "tool" {
		s.appendReplay(historicalToolResultTranscript(m.Name, m))
		return
	}
	if m.Role == "assistant" && len(m.ToolCalls) > 0 {
		s.normalizeAssistantToolCalls(input, idx, m)
		return
	}
	if len(m.ToolCalls) > 0 {
		s.appendReplay(historicalToolCallTranscript(m))
		return
	}
	msg := map[string]any{"role": m.Role}
	if m.Content != "" || len(m.ContentParts) > 0 {
		msg["content"] = openAICompatibleMessageContent(m)
	}
	if m.Name != "" {
		msg["name"] = m.Name
	}
	s.msgs = append(s.msgs, msg)
}

func (s *openAINormalizeState) normalizeToolResultMessage(m Message) {
	if toolName, downgraded := s.downgradedToolCalls[m.ToolCallID]; downgraded {
		s.appendReplay(historicalToolResultTranscript(toolName, m))
		return
	}
	if _, structured := s.structuredToolCalls[m.ToolCallID]; !structured {
		s.appendReplay(historicalToolResultTranscript(m.Name, m))
		return
	}
	delete(s.structuredToolCalls, m.ToolCallID)
	msg := map[string]any{
		"role":         m.Role,
		"tool_call_id": m.ToolCallID,
		"content":      openAICompatibleMessageContent(m),
	}
	if m.Name != "" {
		msg["name"] = m.Name
	}
	s.msgs = append(s.msgs, msg)
}

func (s *openAINormalizeState) normalizeAssistantToolCalls(input ProviderMessageNormalizationInput, idx int, m Message) {
	mustDowngrade := input.DisableStructuredToolHistory ||
		(input.Behavior.RequireReasoningContentForToolCalls && m.ReasoningContent == "") ||
		!assistantToolCallsImmediatelyPaired(input.Messages, idx, m.ToolCalls)
	if mustDowngrade {
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				s.downgradedToolCalls[tc.ID] = tc.Function.Name
			}
		}
		s.appendReplay(historicalToolCallTranscript(m))
		return
	}
	msg := map[string]any{
		"role":       m.Role,
		"content":    m.Content,
		"tool_calls": openAICompatibleToolCalls(m.ToolCalls),
	}
	if m.ReasoningContent != "" && (!input.IsLocal || input.Behavior.RequireReasoningContentForToolCalls) {
		msg["reasoning_content"] = m.ReasoningContent
	}
	for _, tc := range m.ToolCalls {
		if tc.ID != "" {
			s.structuredToolCalls[tc.ID] = struct{}{}
		}
	}
	s.msgs = append(s.msgs, msg)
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
	replayContentLinePrefix    = "Assistant content: "
	replayToolCallLinePrefix   = "Assistant requested tool "
	replayToolResultLinePrefix = "Tool result from "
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

// IsProviderReplayTranscript reports whether s contains or consists of the
// tool-history transcript grammar that historicalToolCallTranscript /
// historicalToolResultTranscript synthesise, rather than a clean user answer.
//
// Matches both pure transcript replies and mixed prose+transcript replies
// (recorded on live turn 08c9e695: "Let me record the key facts... Assistant
// requested tool recall_memory with arguments ...").
func IsProviderReplayTranscript(s string) bool {
	if strings.Contains(s, replayToolCallLinePrefix) || strings.Contains(s, replayToolResultLinePrefix) {
		return true
	}
	matched := 0
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, replayContentLinePrefix) {
			return false
		}
		matched++
	}
	return matched > 0
}

// StripProviderReplayTranscript removes lines or trailing fragments matching the
// internal tool-history replay grammar while preserving any plain answer prose.
func StripProviderReplayTranscript(s string) string {
	var kept []string
	for _, rawLine := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, replayToolCallLinePrefix) ||
			strings.HasPrefix(trimmed, replayToolResultLinePrefix) ||
			strings.HasPrefix(trimmed, replayContentLinePrefix) {
			continue
		}
		line := trimmed
		for _, marker := range []string{replayToolCallLinePrefix, replayToolResultLinePrefix} {
			if idx := strings.Index(line, marker); idx >= 0 {
				line = strings.TrimSpace(line[:idx])
			}
		}
		if line != "" {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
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
	hasTextPart := false
	for _, part := range m.ContentParts {
		if part.Type == ContentPartText && strings.TrimSpace(part.Text) != "" {
			hasTextPart = true
			break
		}
	}
	parts := make([]map[string]any, 0, len(m.ContentParts)+1)
	if !hasTextPart && strings.TrimSpace(m.Content) != "" {
		parts = append(parts, map[string]any{"type": "text", "text": m.Content})
	}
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
			if strings.TrimSpace(projection) != "" && !strings.Contains(m.Content, projection) {
				parts = append(parts, map[string]any{"type": "text", "text": projection})
			}
		default:
			projection := contentPartProjectionLine(part)
			if strings.TrimSpace(projection) != "" && !strings.Contains(m.Content, projection) {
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
