package pipeline

import (
	"encoding/json"

	"roboticus/internal/llm"
)

// Bounded-capture caps for the per-turn assembled-prompt instrumentation. The
// capture is RCA evidence (it lets a stale-line "history bleed" be byte-proven
// from recorded state), NOT a verbatim transcript, so each message content is
// clipped and the whole-turn payload is capped. These piggyback on the existing
// turn_diagnostics per-turn write, so the bounds also protect that row (and the
// 764MB-and-once-corrupted state.db) from an unbounded TEXT column.
const (
	// maxCapturedMessageBytes clips each message's content. Enough to carry a
	// distinctive line (the bleed signature) plus surrounding context, while
	// keeping any single tool-result/system-prompt blob from dominating the turn.
	maxCapturedMessageBytes = 2 * 1024
	// maxCapturedPromptBytes caps the total captured content bytes across all
	// messages in a turn. Once exceeded, remaining messages are dropped and the
	// capture is marked clipped. Conservative relative to the ~35KB/turn the
	// operator identified as the existing per-turn trace ceiling.
	maxCapturedPromptBytes = 32 * 1024
)

// capturedMessage is one bounded, self-describing message in the assembled-prompt
// capture: role + (clipped) content, plus markers a reader uses to know whether
// the content was clipped and how large the original was.
type capturedMessage struct {
	Role string `json:"role"`
	// ContextKind disambiguates HOW the content entered the prompt — role alone
	// cannot (a "system" message may be the preamble, memory, or a topic summary;
	// a "user"/"assistant" line may be raw history or the current turn). This is
	// the load-bearing field for a history-bleed RCA: a stale line tagged
	// "history" entered via raw replay, "topic_summary" via off-topic summary,
	// "memory" via recall.
	ContextKind string `json:"context_kind,omitempty"`
	Content     string `json:"content"`
	Truncated   bool   `json:"truncated,omitempty"`
	TotalBytes  int    `json:"total_bytes"`
	// ToolCallIDs are the ids this assistant message REQUESTED, and ToolCallID the id a tool
	// message ANSWERS. Ids only -- never arguments or output, which the content clip above already
	// bounds and which would put tool payloads into the trail.
	//
	// WHY (recorded, release soak 2026-08-15). A provider rejected an assembled request outright:
	// "an assistant message with 'tool_calls' must be followed by tool messages responding to each
	// 'tool_call_id'. The following tool_call_ids did not have response messages: request_tools:5".
	// This capture is the one place recording what was actually assembled, and it stored role and
	// content ONLY -- so the malformed pairing, the entire substance of the failure, was invisible
	// in recorded state. The RCA could confirm THAT the request was malformed only because the
	// provider named the id, and could not confirm WHICH assembly step broke it. A diagnostic that
	// omits the field a failure is about shares that failure's blind spot.
	ToolCallIDs []string `json:"tool_call_ids,omitempty"`
	ToolCallID  string   `json:"tool_call_id,omitempty"`
}

// capturedPrompt is the bounded capture of the messages array actually assembled
// for the LLM on a turn. TotalMessages records how many messages were assembled
// (so a reader can tell how many were dropped under the per-turn cap), and
// Clipped marks that the per-turn byte cap forced messages to be dropped.
type capturedPrompt struct {
	Messages      []capturedMessage `json:"messages"`
	TotalMessages int               `json:"total_messages"`
	Clipped       bool              `json:"clipped,omitempty"`
}

// captureAssembledPrompt produces a bounded, self-describing JSON capture of the
// messages array actually sent to the LLM. Roles and ordering are preserved so an
// RCA can see whether a stale line entered via raw history (a prior assistant/user
// turn) vs recall (an injected system/context message). Each message content is
// clipped to maxCapturedMessageBytes and the total is capped at
// maxCapturedPromptBytes; both clips are marked so the reader never mistakes a
// clip for the real prompt.
func captureAssembledPrompt(msgs []llm.Message) string {
	out := capturedPrompt{TotalMessages: len(msgs)}
	budget := maxCapturedPromptBytes
	for _, m := range msgs {
		if budget <= 0 {
			out.Clipped = true
			break
		}
		content := m.Content
		total := len(content)
		var callIDs []string
		for _, tc := range m.ToolCalls {
			callIDs = append(callIDs, tc.ID)
		}
		truncated := false
		limit := maxCapturedMessageBytes
		if limit > budget {
			limit = budget
		}
		if len(content) > limit {
			content = content[:limit]
			truncated = true
		}
		budget -= len(content)
		out.Messages = append(out.Messages, capturedMessage{
			Role:        m.Role,
			ContextKind: m.ContextKind,
			Content:     content,
			Truncated:   truncated,
			TotalBytes:  total,
			ToolCallIDs: callIDs,
			ToolCallID:  m.ToolCallID,
		})
	}
	if len(out.Messages) < len(msgs) {
		out.Clipped = true
	}
	buf, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	return string(buf)
}
