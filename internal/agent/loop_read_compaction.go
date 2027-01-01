package agent

import (
	"context"
	"slices"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// readPageToolName is the browser read whose results supersede one another.
const readPageToolName = "browser_read_page"

// largeContextWindowKeepsSupersededText is the model-context-window boundary (in tokens) above which
// superseded tool text is preserved (dead browser element refs are still dropped). Below it, the
// superseded body is compacted too, because accumulation risks local-context overflow; above it
// (a cloud-scale window) that pressure does not exist and dropping prior text could hurt multi-item
// comparisons. This is a policy of the compaction mechanism, not of individual tools (KOP-178).
const largeContextWindowKeepsSupersededText = 100_000

// supersededReadCompactionPressureRatio is the minimum estimated session token
// occupancy (as a fraction of modelContextWindow) required before non-browser
// supersession compaction mutates earlier tool results in place. Below this
// threshold, keeping earlier tool outputs append-only preserves the local
// llama.cpp KV prefix cache across ReAct iterations instead of invalidating it
// mid-turn. browser_read_page is exempt because stale element refs must always
// be stripped.
const supersededReadCompactionPressureRatio = 0.60

// reclaimSupersededReads is the ONE place a stored tool result triggers supersession compaction,
// called from every path that stores one. Tools opt in by implementing
// agenttools.SupersessionCompactor (KOP-178) so supersession policy is declared on each tool
// rather than hardcoded to a single tool name.
func (l *Loop) reclaimSupersededReads(ctx context.Context, session *Session, toolName string, isError bool) {
	if isError {
		return
	}
	compactor := l.supersessionCompactorFor(toolName)
	if compactor == nil {
		return
	}
	windowTokens := l.modelContextWindow()
	if !shouldCompactSupersededRead(session, toolName, windowTokens) {
		return
	}
	keepText := windowTokens >= largeContextWindowKeepsSupersededText
	n, beforeTok, afterTok := compactSupersededToolResultsWithTokens(session, toolName, compactor, keepText)
	if n == 0 {
		return
	}
	reclaimedTok := beforeTok - afterTok
	if reclaimedTok < 0 {
		reclaimedTok = 0
	}
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		if toolName == readPageToolName {
			obs.RecordEvent("superseded_read_pages_compacted", "info",
				"older browser_read_page results compacted",
				"A newer browser_read_page superseded earlier reads; the framework reclaimed their dead element refs, and (on a small context window) their page text, to avoid a context overflow that would end the workflow. The live read is untouched.",
				map[string]any{
					"compacted_reads":      n,
					"page_text_dropped":    !keepText,
					"model_context_window": windowTokens,
					"tokens_before":        beforeTok,
					"tokens_after":         afterTok,
					"tokens_reclaimed":     reclaimedTok,
				})
			return
		}
		obs.RecordEvent("superseded_tool_outputs_compacted", "info",
			"older superseded tool results compacted",
			"A newer call to the same tool with a matching supersession key replaced earlier results to preserve context budget. The newest result is untouched.",
			map[string]any{
				"tool_name":            toolName,
				"compacted_results":    n,
				"keep_text":            keepText,
				"model_context_window": windowTokens,
				"tokens_before":        beforeTok,
				"tokens_after":         afterTok,
				"tokens_reclaimed":     reclaimedTok,
			})
	}
}

func (l *Loop) supersessionCompactorFor(toolName string) agenttools.SupersessionCompactor {
	if l != nil && l.tools != nil {
		if tool := l.tools.Get(toolName); tool != nil {
			if c, ok := tool.(agenttools.SupersessionCompactor); ok {
				return c
			}
		}
	}
	if toolName == readPageToolName {
		return &agenttools.BrowserReadPageTool{}
	}
	return nil
}

// shouldCompactSupersededRead gates in-place mutation of earlier tool results.
// browser_read_page always compacts so dead element refs cannot be clicked.
// Other tools only mutate earlier results when the session is approaching the
// model context window, keeping normal multi-step turns strictly append-only
// for local KV-cache reuse.
func shouldCompactSupersededRead(session *Session, toolName string, windowTokens int) bool {
	if toolName == readPageToolName || windowTokens <= 0 || session == nil {
		return true
	}
	threshold := int(float64(windowTokens) * supersededReadCompactionPressureRatio)
	return estimateSessionMessageTokens(session) >= threshold
}

func estimateSessionMessageTokens(session *Session) int {
	total := 0
	for _, msg := range session.Messages() {
		total += llm.EstimateTokens(msg.Content)
		for _, tc := range msg.ToolCalls {
			total += llm.EstimateTokens(tc.Function.Name) + llm.EstimateTokens(tc.Function.Arguments)
		}
	}
	return total
}

// compactSupersededToolResults finds the newest tool result for toolName, derives its supersession
// key via compactor.SupersessionKey, and compacts every older tool result for the same toolName
// whose key matches. The newest result is always left untouched.
func compactSupersededToolResults(session *Session, toolName string, compactor agenttools.SupersessionCompactor, keepText bool) int {
	n, _, _ := compactSupersededToolResultsWithTokens(session, toolName, compactor, keepText)
	return n
}

func compactSupersededToolResultsWithTokens(session *Session, toolName string, compactor agenttools.SupersessionCompactor, keepText bool) (int, int, int) {
	if session == nil || compactor == nil {
		return 0, 0, 0
	}
	msgs := session.Messages()
	argsByCallID := make(map[string]string)
	for _, msg := range msgs {
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}
		for _, tc := range msg.ToolCalls {
			if tc.ID != "" {
				argsByCallID[tc.ID] = tc.Function.Arguments
			}
		}
	}

	newest := -1
	var newestKey string
	for i, msg := range slices.Backward(msgs) {
		if msg.Role == "tool" && msg.Name == toolName {
			key, ok := compactor.SupersessionKey(argsByCallID[msg.ToolCallID])
			if !ok {
				return 0, 0, 0
			}
			newest = i
			newestKey = key
			break
		}
	}
	if newest < 0 {
		return 0, 0, 0
	}

	compactedCount := 0
	tokensBefore := 0
	tokensAfter := 0
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)
	for i := 0; i < newest; i++ {
		if out[i].Role != "tool" || out[i].Name != toolName {
			continue
		}
		olderKey, ok := compactor.SupersessionKey(argsByCallID[out[i].ToolCallID])
		if !ok || olderKey != newestKey {
			continue
		}
		compacted, ok := compactor.CompactSuperseded(out[i].Content, out[i].Metadata, keepText)
		if !ok {
			continue
		}
		tokensBefore += llm.EstimateTokens(out[i].Content)
		tokensAfter += llm.EstimateTokens(compacted)
		out[i].Content = compacted
		compactedCount++
	}
	if compactedCount > 0 {
		session.SetMessages(out)
	}
	return compactedCount, tokensBefore, tokensAfter
}
