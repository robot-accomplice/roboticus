// Code organization: part of package agent, split by responsibility (~500-line cap).
package agent

import "kopos/internal/llm"

// placeDynamicGrounding puts the dynamic grounding block at the LAST position in the request
// that keeps the user's instruction readable, so the llama.cpp KV prefix survives everything
// in front of it.
//
// The block carries the per-inference local time, the selected-tool count and the proof
// obligations, so its bytes change on EVERY inference. llama.cpp caches a longest common
// prefix, so every token after this block re-prefills each time. Its position is therefore
// the single largest latency decision in the assembled prompt, and the rule is: put it as
// late as the answer quality allows.
//
// TWO CASES, because "the latest user message" is not the same thing in each.
//
// Case 1, a NEW user turn. The user's message is the last thing in the request, give or take
// the trailing overlay, which restates the instruction and is deliberately kept after it
// (RCA web_chat_stream_liveness, section 8). Grounding goes in FRONT of the user message.
// It must: on the exact recorded request, the bundled 3B answered "answer with only READY"
// 1 of 16 times with grounding and memory AFTER the instruction, and 16 of 16 with both in
// front of it (v1.7.0 RCA continuity_topic_anchor_ready). Nothing cacheable follows, so the
// late position costs nothing.
//
// Case 2, a CONTINUATION inside one ReAct turn. The model has called tools, and their results
// are appended as role "tool" after the user's question. The latest user message is now the
// ORIGINAL question at the FRONT of the turn, so inserting in front of it puts a block that
// changes every inference ahead of the whole tool history. Measured on loyd (2026-11-21, run
// 263c5da5, the 703s TOOL_USE row): cache_n was pinned at exactly 5287 tokens, the static
// preamble, for all NINE attempts, while prompt_n climbed 675 -> 8990. 43,838 tokens were
// re-prefilled inside one turn, 345 seconds at the measured 127 tok/s, and prefill was 436s
// of the 703s. This is the same defect the cross-turn placement removed (RCA 9ce3b5ec),
// reappearing one scope down, because the fix tested "latest user message" and not "is
// anything else after it".
//
// So: grounding goes last of all when the turn has already produced assistant or tool
// messages. The user's instruction is no longer the last thing the model reads in that case
// either way, so the quality property the front placement protects is not available to
// protect, and the tool results it must reason over stay closest to the generation point.
func placeDynamicGrounding(messages []llm.Message, msg llm.Message) []llm.Message {
	lastUser, lastExchange := -1, -1
	for i, m := range messages {
		switch m.Role {
		case "user":
			lastUser = i
		case "assistant", "tool":
			lastExchange = i
		}
	}
	// No user message at all (an agent-initiated turn), or the turn is mid-ReAct: append.
	if lastUser < 0 || lastExchange > lastUser {
		return append(messages, msg)
	}
	return append(messages[:lastUser], append([]llm.Message{msg}, messages[lastUser:]...)...)
}
