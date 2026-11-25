// Code organization: part of package llm, split from tool_message_normalization.go (~500-line cap).

package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// downgradeInvalidToolCallArgs replaces every assistant message that carries a tool call with
// arguments that are not valid JSON, and the tool results paired with it, by the replay transcript
// that the OpenAI normalizer already uses for history it cannot send structured.
//
// WHY (KOP-422). A model that hits the output-token limit inside a write_file call emits
// arguments that stop mid-string. The agent rejects the call but keeps the message in the turn
// history. Sent verbatim, llama-server rejects the WHOLE request before inference:
//
//	500 Failed to parse tool call arguments as JSON ... missing closing quote
//
// (arnold turn d6bf3a8e, seq 58). The Ollama normalizer failed the whole request on the same
// input. So the repair runs HERE, before any normalizer, and every provider path inherits it.
//
// The whole assistant message is downgraded, not only the bad call: the transcript keeps the
// message's own content and its other calls, and a half-structured message cannot stay paired.
// It returns the reason for the provider-attempt event, or "" when nothing changed.
func downgradeInvalidToolCallArgs(msgs []Message) ([]Message, string) {
	var notes []string
	downgraded := make(map[string]string)
	out := make([]Message, 0, len(msgs))
	lastTranscript := -1
	appendTranscript := func(content string) {
		if lastTranscript >= 0 && lastTranscript == len(out)-1 {
			out[lastTranscript].Content += "\n" + content
			return
		}
		out = append(out, Message{Role: "assistant", Content: content})
		lastTranscript = len(out) - 1
	}
	for _, m := range msgs {
		if m.ToolCallID != "" {
			if name, ok := downgraded[m.ToolCallID]; ok {
				appendTranscript(historicalToolResultTranscript(name, m))
				continue
			}
		}
		if m.Role == "assistant" && hasInvalidToolCallArgs(m.ToolCalls) {
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					downgraded[tc.ID] = tc.Function.Name
				}
				if !toolCallArgsValid(tc.Function.Arguments) {
					notes = append(notes, fmt.Sprintf("%s id=%s args_bytes=%d", tc.Function.Name, tc.ID, len(tc.Function.Arguments)))
				}
			}
			appendTranscript(historicalToolCallTranscript(m))
			continue
		}
		out = append(out, m)
	}
	if len(notes) == 0 {
		return msgs, ""
	}
	return out, "downgraded tool calls with invalid JSON arguments to replay transcript: " + strings.Join(notes, "; ")
}

func hasInvalidToolCallArgs(calls []ToolCall) bool {
	for _, tc := range calls {
		if !toolCallArgsValid(tc.Function.Arguments) {
			return true
		}
	}
	return false
}

func joinNormalizationReasons(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// toolCallArgsValid treats empty arguments as valid: every normalizer already sends them as {}.
func toolCallArgsValid(args string) bool {
	return strings.TrimSpace(args) == "" || json.Valid([]byte(args))
}
