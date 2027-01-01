// Code organization: part of package session, split from session.go (~500-line cap).
package session

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"roboticus/internal/ledgervocab"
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

// AddToolResultWithStatus appends a tool result carrying the executor's TYPED outcome, from
// callers that have one (ledgervocab.ToolCallStatus*).
//
// The status is not a more detailed isError. isError decides whether the model sees an "Error: "
// prefix; the status is what the framework recorded, and the two genuinely differ -- a suppressed
// replay is recorded with isError=false because the model should not be told its call failed,
// while its status still says the framework dropped the call.
//
// It exists so consumers stop reconstructing the outcome from the output text. The guard chain
// previously decided "was this a policy or sandbox denial?" by matching phrases like "absolute
// paths must be in allowed_paths list" against tool output -- a fact the policy engine and the
// sandbox had already established, recoverable only for as long as nobody rephrased an error.
func (s *Session) AddToolResultWithStatus(callID, toolName, output, status string, isError bool) {
	s.addToolResult(callID, toolName, output, status, nil, nil, isError)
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
	// Callers on this path have no typed status of their own; derive the obvious one so the
	// message still carries a status rather than an empty string that reads as "unknown".
	status := ledgervocab.ToolCallStatusSuccess
	if isError {
		status = ledgervocab.ToolCallStatusError
	}
	s.addToolResult(callID, toolName, output, status, metadata, parts, isError)
}

func (s *Session) addToolResult(callID, toolName, output, status string, metadata json.RawMessage, parts []llm.ContentPart, isError bool) {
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
		// The typed outcome alongside it. Not redundant with ToolFailed: this says WHICH
		// outcome, which is how a denial is told from a tool that simply broke, and a
		// suppressed replay carries a status while deliberately not being an error.
		ToolStatus: status,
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

// AssistantContentForCurrentTurn returns the most recent assistant message answering the LATEST
// user message, and "" when nothing has answered it yet.
//
// It exists because LastAssistantContent() is turn-agnostic, and a terminal path that asks "what
// is this turn's answer?" was getting the PREVIOUS turn's. Recorded on the 2026-08-12 adversarial
// soak (turn 16aa74c24c5c4deef41e44cd11fe4680): every draft the model produced was rejected and so
// never committed, the terminal path reached back past the turn boundary, and the user who asked
// "what was that codename I told you to remember?" was answered "4." -- the reply to the preceding
// "what is 2+2?".
//
// The boundary is the last USER message rather than a mark set when the loop starts, because one
// user turn may run the loop more than once -- a guard retry, a delegation, a verifier re-run all
// re-enter on the same session. Those are continuations of the same turn, and an answer already
// committed for it is still this turn's answer.
//
// With no user message at all (isolated loop tests, executor adapters) the whole session counts as
// the current turn, which is the pre-existing turn-agnostic behaviour.
func (s *Session) AssistantContentForCurrentTurn() string {
	start := 0
	for i := len(s.messages) - 1; i >= 0; i-- {
		if s.messages[i].Role == "user" {
			start = i
			break
		}
	}
	for i := len(s.messages) - 1; i >= start; i-- {
		if s.messages[i].Role == "assistant" {
			// An assistant message that carries tool calls is mid-loop planning
			// narration (e.g. "I'll inspect the workspace..."), not a final answer
			// (KOP-488). Return "" so finalizeContent asks the model once with
			// tools off to write a real reply from the turn's tool results.
			if len(s.messages[i].ToolCalls) > 0 {
				return ""
			}
			finalContent := s.messages[i].Content
			if strings.TrimSpace(finalContent) != "" && !strings.Contains(finalContent, "```") {
				if priorBlocks := s.priorToolCallCodeBlocks(start, i); len(priorBlocks) > 0 {
					return strings.TrimSpace(finalContent) + "\n\n" + strings.Join(priorBlocks, "\n\n")
				}
			}
			return finalContent
		}
	}
	return ""
}

var completeFencedCodeBlockRE = regexp.MustCompile("(?s)```[a-zA-Z0-9_-]*\\r?\\n(.*?)\\r?\\n```")

// priorToolCallCodeBlocks returns non-empty, non-tool-call fenced code blocks
// from the most recent earlier assistant tool-call message in the current turn
// (between start and finalIdx). Planning prose outside the fence is never copied,
// preserving the KOP-488 rule while keeping inline code answers that the model
// emitted alongside a write_file call (#303).
func (s *Session) priorToolCallCodeBlocks(start, finalIdx int) []string {
	for i := finalIdx - 1; i >= start; i-- {
		m := s.messages[i]
		if m.Role != "assistant" || len(m.ToolCalls) == 0 || !strings.Contains(m.Content, "```") {
			continue
		}
		matches := completeFencedCodeBlockRE.FindAllStringSubmatch(m.Content, -1)
		var blocks []string
		for _, match := range matches {
			if len(match) < 2 {
				continue
			}
			body := strings.TrimSpace(match[1])
			if body == "" || strings.Contains(body, `"tool_call"`) {
				continue
			}
			blocks = append(blocks, strings.TrimSpace(match[0]))
		}
		if len(blocks) > 0 {
			return blocks
		}
	}
	return nil
}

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

// OrderToolResults puts the tool results for callOrder into that order, in the slots they already
// occupy. Batched execution records a guard-blocked call at once and the batch's results later, so
// the transcript would otherwise list results out of the order the model wrote its calls. A
// provider reads results by position beside the assistant message's calls; call order is the
// stable shape. Messages that are not results for these calls stay where they are.
func (s *Session) OrderToolResults(callOrder []string) {
	rank := make(map[string]int, len(callOrder))
	for i, id := range callOrder {
		rank[id] = i
	}
	var slots []int
	for i, m := range s.messages {
		if _, ok := rank[m.ToolCallID]; ok && m.Role == "tool" {
			slots = append(slots, i)
		}
	}
	results := make([]llm.Message, len(slots))
	for i, slot := range slots {
		results[i] = s.messages[slot]
	}
	sort.SliceStable(results, func(a, b int) bool { return rank[results[a].ToolCallID] < rank[results[b].ToolCallID] })
	for i, slot := range slots {
		s.messages[slot] = results[i]
	}
}

// MarkOutsideAuthor marks the tool result for callID as text that an outside author wrote
// (KOP-311). See llm.Message.OutsideAuthor.
func (s *Session) MarkOutsideAuthor(callID string) {
	for i := len(s.messages) - 1; i >= 0; i-- {
		if s.messages[i].Role == "tool" && s.messages[i].ToolCallID == callID {
			s.messages[i].OutsideAuthor = true
			return
		}
	}
}

// TurnOutsideAuthorSource names the tool of the latest outside-author result in the current turn,
// or "" when the turn read none. The turn starts at the last user message: the session is rebuilt
// for each turn, and only the turn input adds a user message.
//
// A turn whose memory band holds an outside-author row (SetRecalledOutside) and that read no such
// tool result names memory:<tool>: the taint follows the recalled text.
func (s *Session) TurnOutsideAuthorSource() string {
	msgs := s.messages
	for i := len(msgs) - 1; i >= 0; i-- {
		switch {
		case msgs[i].Role == "user":
			return s.recalledOutsideSource()
		case msgs[i].Role == "tool" && msgs[i].OutsideAuthor:
			return msgs[i].Name
		}
	}
	return s.recalledOutsideSource()
}

func (s *Session) recalledOutsideSource() string {
	if len(s.recalledOutside) == 0 {
		return ""
	}
	return RecalledOutsideSourcePrefix + s.recalledOutside[0].Source
}
