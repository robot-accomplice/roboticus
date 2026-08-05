// Code organization: part of package session, split from session.go (~500-line cap).
package session

import (
	"encoding/json"

	"roboticus/internal/llm"
	"roboticus/internal/redact"
)

// AddAssistantMessage appends an assistant message with optional tool calls.
func (s *Session) AddAssistantMessage(content string, toolCalls []llm.ToolCall) {
	s.AddAssistantMessageWithPhase(content, toolCalls, "")
}

// AddAssistantMessageWithReasoning appends an assistant message with
// provider-facing reasoning side-channel state. The reasoning content is used
// only for providers that require same-turn thinking-mode tool-call continuity;
// it is not user-facing answer prose.
func (s *Session) AddAssistantMessageWithReasoning(content, reasoningContent string, toolCalls []llm.ToolCall, phase string) {
	s.addAssistantMessage(content, reasoningContent, toolCalls, phase, "")
}

// AddAssistantMessageWithTopic appends an assistant message with a persisted topic tag.
func (s *Session) AddAssistantMessageWithTopic(content string, toolCalls []llm.ToolCall, topicTag string) {
	s.addAssistantMessage(content, "", toolCalls, "", topicTag)
}

// AddAssistantMessageWithPhase appends an assistant message and records which
// execution phase produced it when the caller knows that provenance.
func (s *Session) AddAssistantMessageWithPhase(content string, toolCalls []llm.ToolCall, phase string) {
	s.addAssistantMessage(content, "", toolCalls, phase, "")
}

func (s *Session) addAssistantMessage(content, reasoningContent string, toolCalls []llm.ToolCall, phase, topicTag string) {
	historyToolCalls := append([]llm.ToolCall(nil), toolCalls...)
	pendingToolCalls := append([]llm.ToolCall(nil), toolCalls...)
	s.messages = append(s.messages, llm.Message{
		Role: "assistant", Content: content, ReasoningContent: reasoningContent, ToolCalls: historyToolCalls, TopicTag: topicTag,
	})
	s.pendingCalls = pendingToolCalls
	s.lastAssistantPhase = phase
	s.pendingAction = DetectPendingActionArtifact(content)
}

// AddToolResult appends a tool result message.
func (s *Session) AddToolResult(callID, toolName, output string, isError bool) {
	s.AddToolResultWithMetadata(callID, toolName, output, nil, isError)
}

// AddToolResultWithMetadata appends a tool result message with optional typed
// metadata preserved for later verification/RCA consumers.
func (s *Session) AddToolResultWithMetadata(callID, toolName, output string, metadata json.RawMessage, isError bool) {
	s.AddToolResultWithContentParts(callID, toolName, output, metadata, nil, isError)
}

// AddToolResultWithContentParts appends a tool result message that additionally
// carries multimodal content parts (for example a camera_capture frame) into the
// model's context, the same canonical llm.ContentPart representation a user-sent
// image carries. Text-only results pass a nil parts slice and behave exactly as
// AddToolResultWithMetadata. The parts are model-produced media, not the tool's
// text output, so credential scrubbing applies only to the text summary.
func (s *Session) AddToolResultWithContentParts(callID, toolName, output string, metadata json.RawMessage, parts []llm.ContentPart, isError bool) {
	// Every tool result is scrubbed of credentials HERE, on the way into context, because this is the
	// one place they all pass through. The previous arrangement scrubbed tool INPUT at persistence and
	// the DISCARDED overflow tail at parking, and left the kept head of the output -- the part the
	// model actually reads and the transcript actually stores -- untouched for every non-browser tool.
	// Identity is not scrubbed: a local file read of the operator's own document must survive intact.
	content, _ := redact.Credentials(output)
	if isError {
		// The scrubbed value, not `output`. An error body is where a failing HTTP call most often
		// echoes the request headers back, so this branch is the one that most needs it.
		content = "Error: " + content
	}
	s.messages = append(s.messages, llm.Message{
		Role: "tool", Content: content, ContentParts: parts, ToolCallID: callID, Name: toolName, Metadata: metadata,
		// The caller's verdict is kept as a fact, not only as the "Error: " prefix above.
		// Guards used to recover it by grepping Content for words like "failed", which
		// misread any tool whose legitimate output contains them (source code, most of all).
		ToolFailed: isError,
	})
	remaining := s.pendingCalls[:0]
	for _, tc := range s.pendingCalls {
		if tc.ID != callID {
			remaining = append(remaining, tc)
		}
	}
	s.pendingCalls = remaining
}

// PendingToolCalls returns tool calls not yet resolved.
func (s *Session) PendingToolCalls() []llm.ToolCall {
	return append([]llm.ToolCall(nil), s.pendingCalls...)
}

// LastAssistantContent returns the most recent assistant message content.
func (s *Session) LastAssistantContent() string {
	for i := len(s.messages) - 1; i >= 0; i-- {
		if s.messages[i].Role == "assistant" {
			return s.messages[i].Content
		}
	}
	return ""
}

// LastAssistantPhase returns the execution phase that produced the most recent
// assistant message when known. Empty string means the provenance was not
// recorded by the caller.
func (s *Session) LastAssistantPhase() string { return s.lastAssistantPhase }

// TurnCount returns the number of user messages (conversation turns).
func (s *Session) TurnCount() int {
	count := 0
	for _, m := range s.messages {
		if m.Role == "user" {
			count++
		}
	}
	return count
}

// MessageCount returns total messages in history.
func (s *Session) MessageCount() int { return len(s.messages) }
