// Code organization: part of package agent, split from loop_think.go by responsibility (~500-line cap).
package agent

import (
	"context"
	"fmt"
	"strings"

	"kopos/internal/llm"
)

const (
	// maxLengthTruncationRetries bounds the answerless finish_reason=length recovery to a
	// SINGLE forced-conclusion continuation per turn: if the model overruns its budget
	// again after being told to answer directly, retrying only burns the serial slot.
	maxLengthTruncationRetries = 1
	// maxTruncatedToolCallRetries bounds finish_reason=length truncated tool-call recoveries
	// per turn so a model can split a large write into smaller calls without infinite looping.
	maxTruncatedToolCallRetries = 3
	// lengthTruncationContinuation forces a direct answer with fresh budget after an
	// answerless length overrun (typically a thinking model that spent the window reasoning).
	lengthTruncationContinuation = "Your previous response was cut off before you produced an answer because it exceeded the generation budget. Answer the user's request now, directly and concisely, with no preamble and no extended reasoning."
)

// handleLengthTruncation intercepts generations that stopped on finish_reason=length:
//  1. Truncated tool calls (#221): arguments are incomplete by definition, so they must
//     never be repaired or dispatched. Record tool_call_truncated_by_length, compact the
//     next prompt, and tell the model to write smaller pieces.
//  2. Answerless overruns: empty content + no tool calls (classically a thinking model
//     that spent its whole window on reasoning_content). Record distinctly and force ONE
//     concise continuation.
//
// Returns handled=false for non-length finishes or non-empty prose answers without tool calls.
func (l *Loop) handleLengthTruncation(ctx context.Context, session *Session, route string, req *llm.Request, resp *llm.Response) (bool, Action) {
	if resp == nil || resp.FinishReason != llm.FinishReasonLength {
		return false, ActionNoOp
	}
	if len(resp.ToolCalls) > 0 {
		return l.handleTruncatedToolCalls(ctx, session, route, req, resp)
	}
	if strings.TrimSpace(resp.Content) != "" {
		return false, ActionNoOp
	}
	l.mu.Lock()
	l.lengthRetries++
	retries := l.lengthRetries
	l.mu.Unlock()

	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("length_truncation_no_answer", "warning",
			"generation hit the token budget before producing an answer",
			"The model stopped on finish_reason=length with empty content: it spent its generation budget (typically a thinking model's reasoning_content) without reaching an answer. Handled as a budget overrun, not no-progress churn.",
			map[string]any{"route": route, "retry": retries})
	}

	if retries > maxLengthTruncationRetries {
		// Forced a conclusion once and it still overran: terminate honestly instead of
		// looping. finalizeContent presents the honest no-answer fallback.
		l.terminate("loop terminated: generation truncated before an answer")
		return true, ActionFinish
	}
	l.schedulePostTruncationCompaction(session, req)
	// One bounded continuation forcing a direct, concise answer with fresh budget.
	artifact := session.BuildContinuationArtifact(lengthTruncationContinuation, continuationInstruction)
	session.SetContinuationArtifact(&artifact)
	return true, ActionThink
}

// handleTruncatedToolCalls refuses to repair or dispatch tool calls emitted in a
// finish_reason=length response (#221). The arguments were cut off mid-stream, so
// repairing them would fabricate or drop parameters (e.g. write_file missing path).
func (l *Loop) handleTruncatedToolCalls(ctx context.Context, session *Session, route string, req *llm.Request, resp *llm.Response) (bool, Action) {
	l.mu.Lock()
	l.truncatedToolRetries++
	retries := l.truncatedToolRetries
	l.mu.Unlock()

	toolNames := make([]string, 0, len(resp.ToolCalls))
	obs := llm.InferenceObserverFromContext(ctx)
	for _, tc := range resp.ToolCalls {
		name := strings.TrimSpace(tc.Function.Name)
		if name == "" {
			name = "unknown"
		}
		toolNames = append(toolNames, name)
		if obs != nil {
			obs.RecordEvent("tool_call_truncated_by_length", "warning",
				"tool call cut off by output length limit",
				"The response ended with finish_reason=length while emitting a tool call. The incomplete call was not repaired or dispatched.",
				map[string]any{
					"route":          route,
					"tool_name":      name,
					"argument_bytes": len(tc.Function.Arguments),
					"output_tokens":  resp.Usage.OutputTokens,
					"retry":          retries,
				})
		}
	}

	if retries > maxTruncatedToolCallRetries {
		l.terminate("loop terminated: tool call repeatedly truncated by output length limit")
		return true, ActionFinish
	}

	l.schedulePostTruncationCompaction(session, req)
	msg := formatTruncatedToolCallMessage(toolNames, resp.Usage.OutputTokens)
	artifact := session.BuildContinuationArtifact(msg, continuationInstruction)
	session.SetContinuationArtifact(&artifact)
	return true, ActionThink
}

func (l *Loop) schedulePostTruncationCompaction(session *Session, req *llm.Request) {
	promptEst := 0
	if req != nil && l.context != nil {
		promptEst = l.context.estimateRequestTokens(req.Messages, req.Tools)
	}
	l.mu.Lock()
	l.compactNextThink = true
	l.lastTruncatedPromptTok = promptEst
	l.mu.Unlock()
	if session != nil {
		invalidatePromptLedger(session.ID)
	}
}

func formatTruncatedToolCallMessage(toolNames []string, outputTokens int) string {
	joined := strings.Join(toolNames, ", ")
	if joined == "" {
		joined = "the tool call"
	}
	if outputTokens > 0 {
		return fmt.Sprintf(
			"Your previous output was cut off by the generation length limit after %d tokens while calling %s, so the tool call was not run. Write smaller pieces — for example, write the file in parts or use edit_file to append.",
			outputTokens, joined,
		)
	}
	return fmt.Sprintf(
		"Your previous output was cut off by the generation length limit while calling %s, so the tool call was not run. Write smaller pieces — for example, write the file in parts or use edit_file to append.",
		joined,
	)
}
