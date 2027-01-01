// Code organization: part of package agent, split from context_request_assembly.go (~500-line cap):
// bounding the newest current-turn evidence chunk so it fits the window instead of shipping whole.
package agent

import (
	"fmt"
	"strings"

	"roboticus/internal/llm"
)

// fitNewestEvidence bounds the newest current-turn evidence chunk to room tokens. The chunk is
// what the turn reasons from next, so it is never dropped; but it shipped unchecked, and one large
// result (loyd turn 9881d39b, 2026-11-25: a mailbox read) pushed the request past the model's
// window, which the provider rejects outright. The assistant's reasoning and the tool calls are kept
// whole. Each tool result keeps its head (where the grounding is, see BoundToolResult) and a notice
// that names the call id to recall the full output from the ledger.
//
// ok is false when room cannot hold the call record plus any head of each result; the caller
// then decides between less room for older steps and a stub.
func (cb *ContextBuilder) fitNewestEvidence(msgs []llm.Message, room int) (out []llm.Message, tokens int, ok bool) {
	fixed, results := 0, 0
	for _, m := range msgs {
		if m.Role == "tool" {
			results++
			continue
		}
		fixed += cb.estimateTokens(m.Content)
	}
	if results == 0 {
		return msgs, fixed, fixed <= room
	}
	perResult := (room - fixed) / results
	out = make([]llm.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "tool" {
			if original := cb.estimateTokens(m.Content); original > perResult {
				// The result is already in its untrusted-content envelope (it is wrapped before
				// budgeting so the envelope is counted). Cut the body only, keep the envelope
				// closed, and put the notice after it: the notice is framework text, not data.
				body, closeLine := splitUntrustedClose(m.Content)
				// The notice's digits only shrink once keep is known, so sizing it with
				// perResult first never under-reserves.
				keep := perResult - cb.estimateTokens(closeLine) -
					cb.estimateTokens(truncatedEvidenceNotice(m.Name, m.ToolCallID, perResult, original))
				if keep <= 0 {
					return nil, 0, false
				}
				head, _ := BoundToolResult(body, keep*cb.charsPerToken())
				m.Content = head + closeLine + truncatedEvidenceNotice(m.Name, m.ToolCallID, keep, original)
				m.ContentParts = nil
			}
		}
		out = append(out, m)
		tokens += cb.estimateTokens(m.Content)
	}
	return out, tokens, true
}

// truncatedEvidenceNotice tells the model that it holds only the head of a result and how to get
// the rest. Without it, a cut result reads as the whole result.
func truncatedEvidenceNotice(name, callID string, keptTokens, originalTokens int) string {
	if strings.TrimSpace(name) == "" {
		name = "tool"
	}
	recall := ""
	if strings.TrimSpace(callID) != "" {
		recall = " Call " + recallMemoryToolName + " with tool_call_id \"" + callID + "\" to retrieve the full output."
	}
	return fmt.Sprintf("\n\n[%s output truncated to fit the context window: the first ~%d of ~%d tokens are shown.%s]",
		name, keptTokens, originalTokens, recall)
}

// olderEvidenceStubCost is what the current-turn evidence chunks between the latest user chunk and
// chunk idx cost once stubbed: the least they need to stay visible as steps that ran.
func (cb *ContextBuilder) olderEvidenceStubCost(chunks []conversationChunk, latestUserChunkIdx, idx int, stage CompactionStage) int {
	cost := 0
	for j := latestUserChunkIdx + 1; j < idx; j++ {
		msgs, _ := cb.renderChunk(chunks[j], j, latestUserChunkIdx, stage)
		_, stubbed := cb.stubChunkToolResults(msgs)
		cost += stubbed
	}
	return cost
}

// newestEvidenceFloorTokens is the least the newest current-turn evidence keeps, even when the
// system prompt and tool definitions leave no room in the input budget. A stub there tells the model
// to recall the result, and the recall is stubbed again: turn 4576f425 recalled recalls for 26 steps.
// The input budget is a soft target; the model window is the hard limit, which the dispatch guard
// enforces.
const newestEvidenceFloorTokens = 1024

// boundNewestEvidence fits the newest current-turn evidence chunk into room tokens. It first fits
// the chunk to what is left after the older steps' stubs, so the turn still sees what it already
// did. When that leaves no room, the newest evidence wins and selectHistory elides the older steps
// (declared to the model). When the room is below newestEvidenceFloorTokens, the chunk gets the
// floor; only a chunk whose call record alone exceeds the floor is stubbed.
func (cb *ContextBuilder) boundNewestEvidence(chunks []conversationChunk, msgs []llm.Message, latestUserChunkIdx, idx int, stage CompactionStage, room int) ([]llm.Message, int) {
	if fitted, tokens, ok := cb.fitNewestEvidence(msgs, room-cb.olderEvidenceStubCost(chunks, latestUserChunkIdx, idx, stage)); ok {
		return fitted, tokens
	}
	if fitted, tokens, ok := cb.fitNewestEvidence(msgs, room); ok {
		return fitted, tokens
	}
	if fitted, tokens, ok := cb.fitNewestEvidence(msgs, max(room, newestEvidenceFloorTokens)); ok {
		return fitted, tokens
	}
	return cb.stubChunkToolResults(msgs)
}
