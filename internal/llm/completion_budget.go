// Code organization: the completion-budget formula lives here so the agent's context
// builder can size the generation-length SHAPING hint from one shared definition.
//
// Length is controlled by generation-time shaping, not a hard max_tokens guillotine (which
// severs in-flight output): the request defaults to no-limit and the assembled prompt carries
// a soft response-space budget derived from this formula.
package llm

// CompletionSafetyMargin reserves tokens between the assembled input and the model's context
// window when deriving the response-space budget, so the shaping hint never advertises space
// that BOS/formatting/off-by-a-few token counting has already consumed.
const CompletionSafetyMargin = 256

// MinCompletionBudget is the floor answer budget: even on a RAM-tight window the shaping hint
// promises at least this much room rather than a zero/negative budget.
const MinCompletionBudget = 512

// reasoningBudgetWindowDivisor matches the chat sidecar's AUTO --reasoning-budget derivation
// (ctxSize / 8, floored at MinCompletionBudget) so pre-call budgeting reserves enough room
// for both reasoning and the final answer.
const reasoningBudgetWindowDivisor = 8

// ReservedOutputTokens returns the minimum output room to keep free inside a model's context
// window: the AUTO reasoning budget plus answer room and CompletionSafetyMargin. Returns 0
// when the window is unknown (<=0).
func ReservedOutputTokens(window int) int {
	if window <= 0 {
		return 0
	}
	reasoning := max(window/reasoningBudgetWindowDivisor, MinCompletionBudget)
	reserved := reasoning + MinCompletionBudget + CompletionSafetyMargin
	if reserved >= window {
		return window / 2
	}
	return reserved
}

// CompletionBudgetForWindow returns the response-space headroom for a given context window:
// window - input - margin, floored to MinCompletionBudget. Returns 0 (unknown) when the window
// is unknown (<=0), so a route with no resolved window emits no size hint rather than a wrong
// one. This is the single source of the budget formula.
func CompletionBudgetForWindow(window, inputTokens int) int {
	if window <= 0 {
		return 0
	}
	if headroom := window - inputTokens - CompletionSafetyMargin; headroom > MinCompletionBudget {
		return headroom
	}
	return MinCompletionBudget
}
