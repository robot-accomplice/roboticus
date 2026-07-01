// Code organization: part of package agent. The context-window-overflow backstop.
//
// The chat template renders every selected tool's full JSON schema inline into the
// system block, so on a hydration-heavy turn the tool preamble — not the
// conversation — is the dominant term and can push the assembled prompt past the
// model's real n_ctx (the recorded strixfeind 400). The preamble's other growable
// terms are already bounded (memory <= residentMemoryCeiling, catalog <= budget/8,
// system prompt via the soul-cap); the hydrated tool schemas were the one unbounded
// term. This backstop caps them so the assembled prompt can never overflow, while
// the mandatory floor stays inviolable (a starved surface that drops
// request_tools/recall_memory is unrecoverable — see ensureFloorPresent).
package agent

import "roboticus/internal/llm"

// boundToolDefsToBudget caps the tool-definition set so its rendered schemas fit
// tokenBudget, evicting non-floor tools that do not fit while keeping the mandatory
// floor unconditionally (even if the floor alone exceeds the budget — an
// over-budget recovery surface beats an unrecoverable one). Original order is
// preserved so the KV-cache prefix is perturbed as little as possible. It is a
// no-op when the full set already fits. Returns the kept set and the eviction count
// (recorded by the caller for RCA; the always-injected catalog keeps every evicted
// tool discoverable, so the model can re-hydrate what it still needs).
func boundToolDefsToBudget(defs []llm.ToolDef, floor map[string]struct{}, tokenBudget int, estimate func(llm.ToolDef) int) (kept []llm.ToolDef, evicted int) {
	total, floorCost := 0, 0
	for _, d := range defs {
		e := estimate(d)
		total += e
		if _, isFloor := floor[d.Function.Name]; isFloor {
			floorCost += e
		}
	}
	if total <= tokenBudget {
		return defs, 0
	}
	// The floor is kept unconditionally, so only non-floor tools compete for what
	// budget remains after the floor is reserved.
	nonFloorRemaining := tokenBudget - floorCost
	kept = make([]llm.ToolDef, 0, len(defs))
	for _, d := range defs {
		if _, isFloor := floor[d.Function.Name]; isFloor {
			kept = append(kept, d)
			continue
		}
		if c := estimate(d); c <= nonFloorRemaining {
			kept = append(kept, d)
			nonFloorRemaining -= c
		}
	}
	return kept, len(defs) - len(kept)
}
