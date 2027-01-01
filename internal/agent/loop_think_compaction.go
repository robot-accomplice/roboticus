// Code organization: part of package agent, split from loop_think.go (~500-line cap):
// pre-call overflow compaction and tool-result placeholder helpers.
package agent

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
)

// so the caller stops the loop instead of sending an over-budget request (#251).
func (l *Loop) compactRequestBeforeCall(ctx context.Context, session *Session, turn int, req *llm.Request) bool {
	if req == nil || l.context == nil {
		return false
	}
	l.mu.Lock()
	forceCompact := l.compactNextThink
	truncTok := l.lastTruncatedPromptTok
	l.compactNextThink = false
	l.lastTruncatedPromptTok = 0
	l.mu.Unlock()

	maxAllowed := l.context.MaxAllowedPromptTokens()
	predictedBefore := l.context.PredictedPromptTokens(req)
	estBefore := l.context.estimateRequestTokens(req.Messages, req.Tools)
	partsBefore := requestTokenBreakdown(l.context, req)
	needCompact := func() bool {
		if forceCompact && (truncTok <= 0 || l.context.estimateRequestTokens(req.Messages, req.Tools) >= truncTok) {
			return true
		}
		return maxAllowed > 0 && l.context.PredictedPromptTokens(req) > maxAllowed
	}
	if !needCompact() {
		return false
	}

	passes := 0
	for passes < maxPreCallCompactionPasses && needCompact() {
		compacted, beforeTok, afterTok := compactRequestOnOverflow(req.Messages)
		if compacted == nil || afterTok >= beforeTok {
			break
		}
		req.Messages = compacted
		passes++
		if forceCompact && truncTok <= 0 {
			forceCompact = false
		}
	}
	predictedAfter := l.context.PredictedPromptTokens(req)
	estAfter := l.context.estimateRequestTokens(req.Messages, req.Tools)
	partsAfter := requestTokenBreakdown(l.context, req)
	stillOverBudget := maxAllowed > 0 && (estAfter > maxAllowed || (predictedAfter > maxAllowed && estAfter > maxAllowed/2))

	if passes > 0 {
		if session != nil {
			invalidatePromptLedger(session.ID)
		}
		log.Warn().
			Str("event", "pre_call_prompt_compacted").
			Str("session", session.ID).
			Int("turn", turn).
			Int("before_tokens", estBefore).
			Int("after_tokens", estAfter).
			Int("predicted_before", predictedBefore).
			Int("predicted_after", predictedAfter).
			Int("max_allowed", maxAllowed).
			Int("passes", passes).
			Msg("compacted prompt before LLM call to stay within input budget and output reserve")
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("pre_call_prompt_compacted", "warning",
				"compacted prompt before LLM call to honor input budget and output reserve",
				"Reduced prompt history/tool results before inference because the calibrated prompt size exceeded input_budget or model_context_window - reserved_output, or followed a length truncation.",
				map[string]any{
					"before_tokens":    estBefore,
					"after_tokens":     estAfter,
					"predicted_before": predictedBefore,
					"predicted_after":  predictedAfter,
					"max_allowed":      maxAllowed,
					"passes":           passes,
					"parts_before":     partsBefore,
					"parts_after":      partsAfter,
				})
		}
	}
	if stillOverBudget {
		log.Warn().
			Str("event", "pre_call_budget_exceeded").
			Str("session", session.ID).
			Int("turn", turn).
			Int("predicted_after", predictedAfter).
			Int("max_allowed", maxAllowed).
			Int("passes", passes).
			Msg("prompt still exceeds input budget after compaction; stopping loop for final reply")
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("pre_call_budget_exceeded", "error",
				"prompt exceeded input budget even after compaction",
				"Compaction could not bring the request within max_allowed, so the over-budget request was not sent.",
				map[string]any{
					"before_tokens":    estBefore,
					"after_tokens":     estAfter,
					"predicted_before": predictedBefore,
					"predicted_after":  predictedAfter,
					"max_allowed":      maxAllowed,
					"passes":           passes,
					"parts_before":     partsBefore,
					"parts_after":      partsAfter,
				})
		}
		return true
	}
	return false
}

// requestTokenBreakdown attributes estimated prompt tokens by request part so
// pre_call_prompt_compacted and pre_call_budget_exceeded show which band drove growth (#251).
func requestTokenBreakdown(cb *ContextBuilder, req *llm.Request) map[string]int {
	parts := map[string]int{
		"system":              0,
		"memory":              0,
		"tool_schemas":        0,
		"tool_results":        0,
		"assistant_text":      0,
		"assistant_reasoning": 0,
		"user":                0,
	}
	if cb == nil || req == nil {
		return parts
	}
	for _, m := range req.Messages {
		toks := cb.estimateTokens(m.Content)
		switch {
		case m.ContextKind == llm.ContextKindMemory:
			parts["memory"] += toks
		case m.Role == "system":
			parts["system"] += toks
		case m.Role == "tool":
			parts["tool_results"] += toks
		case m.Role == "assistant":
			parts["assistant_text"] += toks
			for _, tc := range m.ToolCalls {
				parts["assistant_text"] += cb.estimateTokens(tc.Function.Name) + cb.estimateTokens(tc.Function.Arguments)
			}
			if m.ReasoningContent != "" {
				parts["assistant_reasoning"] += cb.estimateTokens(m.ReasoningContent)
			}
		default:
			parts["user"] += toks
		}
	}
	if len(req.Tools) > 0 {
		parts["tool_schemas"] = cb.estimateRequestTokens(nil, req.Tools)
	}
	return parts
}

// compactRequestOnOverflow aggressively compacts history messages in a copy of msgs
// when the provider rejects a turn with core.ErrContextCapacity (KOP-298) or when
// pre-call budget enforcement needs to shrink the prompt (#251).
// Always preserves system messages and the latest user turn. Returns nil when
// nothing could be reduced.
func compactRequestOnOverflow(msgs []llm.Message) ([]llm.Message, int, int) {
	if len(msgs) <= 2 {
		return nil, 0, 0
	}
	estimateAll := func(ms []llm.Message) int {
		total := 0
		for _, m := range ms {
			total += 4 + llm.EstimateTokens(m.Content)
			if m.ReasoningContent != "" {
				total += llm.EstimateTokens(m.ReasoningContent)
			}
			for _, tc := range m.ToolCalls {
				total += llm.EstimateTokens(tc.Function.Name) + llm.EstimateTokens(tc.Function.Arguments)
			}
		}
		return total
	}
	before := estimateAll(msgs)
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)

	// Pass 0 (#251): strip assistant ReasoningContent first. Reasoning traces
	// can be thousands of tokens per call and are never required to answer from
	// recorded tool results.
	strippedReasoning := false
	for i := range out {
		if out[i].Role == "assistant" && out[i].ReasoningContent != "" {
			out[i].ReasoningContent = ""
			strippedReasoning = true
		}
	}
	if strippedReasoning {
		if after := estimateAll(out); after < before {
			return out, before, after
		}
	}

	// Pass 1: compress older assistant history prose aggressively.
	CompressContextMessages(out, 0.35)
	after := estimateAll(out)
	if after < before {
		return out, before, after
	}

	// Pass 2: if assistant compression did not shrink (e.g. long older user/tool turns),
	// drop the oldest half of non-system messages before the latest user message.
	lastUser := lastUserMessageIndex(out)
	if trimmed := dropOldestPreUserMessages(out, lastUser); trimmed != nil {
		if after = estimateAll(trimmed); after < before {
			return trimmed, before, after
		}
	}

	// Pass 3 (KOP-488): on a single-turn tool loop there is no prior history before
	// lastUser, so Pass 2 has nothing to drop. Compact current-turn tool results
	// (stubbing older results first and preserving the newest) so the retry fits
	// inside n_ctx instead of failing with HTTP 400 exceed_context_size_error.
	if compacted := compactCurrentTurnToolResults(out, lastUser); compacted != nil {
		if after = estimateAll(compacted); after < before {
			return compacted, before, after
		}
	}

	// Pass 4 (#251): if the current turn still exceeds budget after stubbing tool
	// results (e.g. 20 small tool-call rounds), drop the oldest complete
	// (assistant + its tool results) round after lastUser while keeping at least
	// the newest round.
	if trimmed := dropOldestCurrentTurnToolRound(out, lastUser); trimmed != nil {
		if after = estimateAll(trimmed); after < before {
			return trimmed, before, after
		}
	}
	return nil, before, before
}

func dropOldestCurrentTurnToolRound(out []llm.Message, lastUser int) []llm.Message {
	start := max(lastUser+1, 0)
	var roundStarts []int
	for i := start; i < len(out); i++ {
		if out[i].Role == "assistant" {
			roundStarts = append(roundStarts, i)
		}
	}
	// Preserve at least the most recent assistant round.
	if len(roundStarts) <= 1 {
		return nil
	}
	dropFrom := roundStarts[0]
	dropTo := roundStarts[1]
	trimmed := make([]llm.Message, 0, len(out)-(dropTo-dropFrom))
	trimmed = append(trimmed, out[:dropFrom]...)
	trimmed = append(trimmed, out[dropTo:]...)
	return trimmed
}

func lastUserMessageIndex(msgs []llm.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return i
		}
	}
	return -1
}

func dropOldestPreUserMessages(out []llm.Message, lastUser int) []llm.Message {
	if lastUser <= 1 {
		return nil
	}
	var nonSysIdx []int
	for i := 0; i < lastUser; i++ {
		if out[i].Role != "system" {
			nonSysIdx = append(nonSysIdx, i)
		}
	}
	if len(nonSysIdx) == 0 {
		return nil
	}
	dropCount := max(len(nonSysIdx)/2, 1)
	dropSet := make(map[int]bool, dropCount)
	for _, idx := range nonSysIdx[:dropCount] {
		dropSet[idx] = true
	}
	trimmed := make([]llm.Message, 0, len(out)-dropCount)
	for i, m := range out {
		if !dropSet[i] {
			trimmed = append(trimmed, m)
		}
	}
	return trimmed
}

const overflowCompactedToolStub = "[tool output compacted due to context window limit]"

func overflowToolStub(m llm.Message) string {
	if strings.TrimSpace(m.ToolCallID) != "" {
		return toolResultStub(m.Name, m.ToolCallID, m.ToolStatus, m.ToolFailed)
	}
	return overflowCompactedToolStub
}

func compactCurrentTurnToolResults(out []llm.Message, lastUser int) []llm.Message {
	start := max(lastUser+1, 0)
	var toolIdxs []int
	for i := start; i < len(out); i++ {
		if out[i].Role == "tool" && !isCompactedToolResultStub(out[i].Content) && len(out[i].Content) > len(overflowToolStub(out[i])) {
			toolIdxs = append(toolIdxs, i)
		}
	}
	if len(toolIdxs) == 0 {
		return nil
	}
	compacted := make([]llm.Message, len(out))
	copy(compacted, out)
	// Replace older current-turn tool results with placeholders first, keeping the newest intact.
	if len(toolIdxs) > 1 {
		for _, idx := range toolIdxs[:len(toolIdxs)-1] {
			compacted[idx].Content = overflowToolStub(compacted[idx])
		}
		return compacted
	}
	// Only one oversized tool result: strip any untrusted-content wrapper markers
	// (whose internal id= can be mistaken for a tool_call_id) before keeping the
	// head, and append the real tool_call_id stub so recall_memory resolves it (#269).
	idx := toolIdxs[0]
	stripped := strings.TrimSpace(untrustedEnvelopeStripRe.ReplaceAllString(compacted[idx].Content, ""))
	runes := []rune(stripped)
	half := max(len(runes)/2, 1)
	stub := overflowToolStub(compacted[idx])
	candidate := string(runes[:half]) + "\n" + stub
	if len(candidate) >= len(compacted[idx].Content) {
		candidate = stub
	}
	compacted[idx].Content = candidate
	return compacted
}

// buildThinkRequest constructs the think-phase LLM request, layering a
// continuation brief as a trailing system overlay when present and applying
// the artifact-write phase constraint.
//
// Working-memory / trailing-overlay: when a continuation artifact is present,
// we layer the continuation brief as a TRAILING SYSTEM OVERLAY on top
// of the full session history rather than replacing history with a
// synthetic 2-message scaffold. Previously the continuation path
// called BuildRequestWithMessages(session, continuation.Messages()),
// which dropped every prior user/assistant/tool turn for the
// duration of the continuation think — the model lost the original
// user task and was answering a synthetic re-extraction of it
// instead of the real conversation.
//
// Architecture-rule anchor: docs/architecture-rules-diagrams.md
// §6.7 "ReAct Reflection Memory Layering". TOTOF / continuation are
// a tighter action-request lens layered on top of conversation
