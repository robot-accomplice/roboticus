// Code organization: part of package agent, split by responsibility (~500-line cap).
package agent

import "roboticus/internal/llm"

// placeDynamicGrounding puts the dynamic grounding block in front of the turn's last user
// message, on every call of the turn. With no user message (an agent-initiated turn) it goes last.
//
// The block carries the local time, the selected tools ("## Selected Tools") and the proof
// obligations. The daemon builds it once per turn, so its bytes are constant within a turn.
//
// Why in front of the user message: on the exact recorded request, the bundled 3B answered
// "answer with only READY" 1 of 16 times with grounding and memory AFTER the instruction, and
// 16 of 16 with both in front of it (v1.7.0 RCA continuity_topic_anchor_ready). The model must
// also read the tool list before the task.
//
// Why on every call, also mid-ReAct: llama.cpp reuses its KV cache only for the longest common
// prefix. An earlier rule appended the block last once the turn had tool results, on the premise
// that its bytes changed on every inference (run 263c5da5, 2026-11-21). They no longer do. That
// rule moved the block between call 1 and call 2 of each turn, and as a trailing message the
// next call dropped it, so each call re-read its whole tail. Measured on a 21-call EA turn
// (2026-11-25). In a fixed position, each call of a turn starts with the previous call.
func placeDynamicGrounding(messages []llm.Message, msg llm.Message) []llm.Message {
	lastUser := lastUserIndex(messages)
	if lastUser < 0 {
		return append(messages, msg)
	}
	return append(messages[:lastUser], append([]llm.Message{msg}, messages[lastUser:]...)...)
}

// lastUserIndex returns the index of the last user message, or -1.
func lastUserIndex(messages []llm.Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return i
		}
	}
	return -1
}

// placeOverlayNotes inserts the first anchored notes at overlayAnchor and appends the rest, the
// loop's continuation brief and then the output-contract note, at the end.
//
// WHY two positions. The session notes are set by the pipeline once per turn, so at a fixed anchor
// they never change the prefix. The continuation brief is rebuilt after every tool result (the
// web-read or generic instruction, plus any new open issue), so at the anchor each change rewrote
// the turn from there on: 8 of 18 calls of the 35B bars turn ac9f7a5a (2026-12-07), and 837 s of
// re-reading across the eight bench tasks. At the tail a change costs only the brief, and its "the
// tool results above" is true. The contract note stays last, the position the replay measured
// (pipeline outputContractNote).
func placeOverlayNotes(messages, notes []llm.Message, anchored int) []llm.Message {
	if anchored > 0 {
		at := overlayAnchor(messages)
		messages = append(messages[:at], append(append([]llm.Message(nil), notes[:anchored]...), messages[at:]...)...)
	}
	return append(messages, notes[anchored:]...)
}

// overlayAnchor returns where the anchored overlay notes go: right after the first exchange
// (an assistant message and its tool results) that follows the turn's last user message. With
// no exchange yet, or no user message, it returns len(messages), the end.
//
// The anchored notes are constant within a turn (the pipeline sets them before the loop), so a
// fixed anchor keeps each call of the turn a prefix of the next. At the end they formed a trailing
// message that the next call replaced with a tool exchange. Later system messages in history, such
// as the instruction reminder, still append.
func overlayAnchor(messages []llm.Message) int {
	lastUser := lastUserIndex(messages)
	if lastUser < 0 {
		return len(messages)
	}
	for i := lastUser + 1; i < len(messages); i++ {
		if messages[i].Role != "assistant" {
			continue
		}
		j := i + 1
		for j < len(messages) && messages[j].Role == "tool" {
			j++
		}
		return j
	}
	return len(messages)
}
