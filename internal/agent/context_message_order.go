// Code organization: part of package agent, split by responsibility (~500-line cap).
package agent

import "kopos/internal/llm"

// insertBeforeLatestUser places msg directly in front of the latest user message, or appends it when
// the request has none (an agent-initiated turn). The request assembly uses it for the dynamic
// grounding:
//
// Dynamic grounding (per-inference local time + selected-tool count + proof obligations)
// goes AFTER the prior conversation history and directly BEFORE the current user turn.
//
// After the prior history: its per-inference change (the timestamp) then invalidates only the
// tokens from the grounding on, so the static preamble AND the prior history reuse the llama.cpp
// KV cache; placing it before the history capped reuse at the static prefix and re-prefilled the
// whole history every inference, the dominant local-host latency (recorded-state RCA, 9ce3b5ec).
//
// Before the current user turn: the user's instruction must be the last thing the model reads.
// It used to be emitted last of all. The local consolidation (e6ce8b89) folded it to the front
// for every local model a week later, which hid the cost until 6e1ac1a8 stopped consolidating
// templates that accept a trailing system message. Then, on the exact recorded request, the
// bundled 3B answered "answer with only READY" 1 of 16 times with grounding and memory after the
// instruction and 16 of 16 with both in front of it (v1.7.0 RCA continuity_topic_anchor_ready).
// The trailing overlay is not moved: it restates the instruction and its contract, and it helps
// after the user turn (RCA web_chat_stream_liveness, section 8). Token cost was accounted in
// injectPreamble, so the budget is unchanged.
func insertBeforeLatestUser(messages []llm.Message, msg llm.Message) []llm.Message {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return append(messages[:i], append([]llm.Message{msg}, messages[i:]...)...)
		}
	}
	return append(messages, msg)
}
