// Code organization: part of package agent, split from context.go (~500-line cap).
// Calibrates prompt-budget enforcement against the provider's measured prompt_tokens (KOP-498).
package agent

import "roboticus/internal/llm"

// estimateRequestTokens returns the estimated token size of the full request:
// all messages (system prompt, memory, overlays, history, tool calls, reasoning)
// plus all tool schemas.
func (cb *ContextBuilder) estimateRequestTokens(msgs []llm.Message, tools []llm.ToolDef) int {
	total := 0
	for _, m := range msgs {
		total += cb.estimateTokens(m.Content)
		if m.ReasoningContent != "" {
			total += cb.estimateTokens(m.ReasoningContent)
		}
		for _, tc := range m.ToolCalls {
			total += cb.estimateTokens(tc.Function.Name + tc.Function.Arguments)
		}
	}
	for _, td := range tools {
		total += cb.estimateTokens(td.Function.Name + td.Function.Description + string(td.Function.Parameters))
	}
	return total
}

// RecordMeasuredPrompt records the provider's actual prompt_tokens for a sent
// request so subsequent calls calibrate against the real prompt size
// (measured base + estimate of what changed since) rather than an uncalibrated
// character estimate.
func (cb *ContextBuilder) RecordMeasuredPrompt(req *llm.Request, actualPromptTokens int) {
	if cb == nil || req == nil || actualPromptTokens <= 0 {
		return
	}
	est := cb.estimateRequestTokens(req.Messages, req.Tools)
	overhead := max(0, actualPromptTokens-est)
	cb.promptCalibMu.Lock()
	cb.measuredPromptOverhead = overhead
	cb.promptCalibMu.Unlock()
}

func (cb *ContextBuilder) measuredOverhead() int {
	if cb == nil {
		return 0
	}
	cb.promptCalibMu.Lock()
	defer cb.promptCalibMu.Unlock()
	return cb.measuredPromptOverhead
}

// PredictedPromptTokens returns the calibrated prompt size for req: the full
// request estimate plus any provider-measured unestimated overhead from the
// previous call.
func (cb *ContextBuilder) PredictedPromptTokens(req *llm.Request) int {
	if cb == nil || req == nil {
		return 0
	}
	return cb.estimateRequestTokens(req.Messages, req.Tools) + cb.measuredOverhead()
}

// MaxAllowedPromptTokens returns the hard pre-call prompt ceiling: the lesser
// of the operative input budget and model_context_window - reserved_output.
func (cb *ContextBuilder) MaxAllowedPromptTokens() int {
	if cb == nil {
		return 0
	}
	limit := cb.InputBudget()
	if w := cb.config.ModelContextWindow; w > 0 {
		if windowCeiling := w - llm.ReservedOutputTokens(w); windowCeiling > 0 && (limit <= 0 || windowCeiling < limit) {
			limit = windowCeiling
		}
	}
	return limit
}
