// Code organization: the completion-budget formula lives here so the pre-routing
// context builder (agent package) and the per-attempt executing-model recompute
// (service_attempt) share ONE formula instead of two drifting copies.
package llm

// CompletionSafetyMargin reserves tokens between the assembled input plus the completion
// budget and the hard context window, so BOS/formatting/off-by-a-few token counting never
// tips a request over the model's --ctx-size (which 400s on overflow).
const CompletionSafetyMargin = 256

// MinCompletionBudget is the floor answer budget: even on a RAM-tight window a turn must get
// enough room for a short answer rather than a zero/negative cap.
const MinCompletionBudget = 512

// CompletionBudgetForWindow bounds generation (max_tokens) to the real answer headroom for a
// given context window: window - input - margin, floored to MinCompletionBudget. Returns 0
// (no cap, let the provider decide) when the window is unknown (<=0), so a route with no
// resolved window is never handed a wrong ceiling. This is the single source of the budget
// formula; the agent's pre-routing budget and the per-attempt recompute both call it.
func CompletionBudgetForWindow(window, inputTokens int) int {
	if window <= 0 {
		return 0
	}
	if headroom := window - inputTokens - CompletionSafetyMargin; headroom > MinCompletionBudget {
		return headroom
	}
	return MinCompletionBudget
}

// CompletionBudgetForModel resolves the given model's context window and returns the completion
// budget for the request messages. Returns 0 when the model's window is unknown, so the caller
// keeps whatever budget it already had rather than guessing a window that might overflow.
func CompletionBudgetForModel(model string, messages []Message) int {
	window := ContextWindowForModel(model)
	if window <= 0 {
		return 0
	}
	return CompletionBudgetForWindow(window, sumRequestMessageTokens(messages))
}

// sumRequestMessageTokens estimates the input tokens of a request's messages using the
// package's canonical estimator (the same one the request-footprint accounting uses).
func sumRequestMessageTokens(messages []Message) int {
	total := 0
	for _, m := range messages {
		total += EstimateTokens(messageTextForFootprint(m))
	}
	return total
}

// applyExecutingModelBudget recomputes a request's completion budget against the model that
// will ACTUALLY execute this attempt, when the request opted into auto-budgeting. MaxTokens is
// assembled pre-routing against the PRIMARY model's window (daemon_adapters_execution wiring),
// so without this a fallback to a different-window model is budgeted by the wrong window --
// collapsing to MinCompletionBudget (chopping replies mid-message) on a larger fallback, or
// over-budgeting a smaller one into a provider-side truncation. A 0 result (unknown window)
// leaves MaxTokens as-is. Requests that did not opt in (a deliberate fixed cap) are untouched.
func applyExecutingModelBudget(req *Request, model string) {
	if req == nil || !req.AutoCompletionBudget {
		return
	}
	if b := CompletionBudgetForModel(model, req.Messages); b > 0 {
		req.MaxTokens = b
	}
}
