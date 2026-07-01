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

import (
	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// toolPreambleReserveDivisor reserves budget/N of the input budget for the bounded
// tool catalog (itself capped at budget/8) PLUS a minimum conversation/overlay
// floor, so the hydrated tool schemas cannot consume the whole budget and starve
// history. Conservative by design: on a normal 2-3 tool turn the tool allotment is
// far larger than the schemas cost, so eviction fires only when hydration genuinely
// dominates. This divisor is the reviewable tuning knob (see toolPreambleBudget).
const toolPreambleReserveDivisor = 4

// toolPreambleBudget returns how many tokens the hydrated tool schemas may claim
// before the backstop evicts, given the input budget and what the system prompt and
// memory already consumed. It reserves budget/toolPreambleReserveDivisor for the
// bounded catalog and a minimum conversation/overlay floor. Floors at 0 so a host
// too small even for the reserves collapses tools to the mandatory floor rather
// than computing a negative budget.
func toolPreambleBudget(budget, sysTokens, memTokens int) int {
	if b := budget - sysTokens - memTokens - budget/toolPreambleReserveDivisor; b > 0 {
		return b
	}
	return 0
}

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

// boundToolPreamble is the single wiring point of the context-overflow backstop:
// injectPreamble calls it after accounting the (unbounded) hydrated tool schemas. It
// caps cb.toolDefs to toolPreambleBudget via boundToolDefsToBudget, recomputes the
// tool token count from the kept set, and logs any eviction (fail-loud). No-op when
// the tools already fit.
func (cb *ContextBuilder) boundToolPreamble(st *buildState) {
	toolBudget := toolPreambleBudget(st.budget, st.sysTokCount, st.memTokCount)
	if st.toolTokCount <= toolBudget {
		return
	}
	floor := make(map[string]struct{})
	for _, n := range agenttools.MandatoryToolFloor() {
		floor[n] = struct{}{}
	}
	est := func(td llm.ToolDef) int {
		return cb.estimateTokens(td.Function.Name + td.Function.Description + string(td.Function.Parameters))
	}
	var evicted int
	if cb.toolDefs, evicted = boundToolDefsToBudget(cb.toolDefs, floor, toolBudget, est); evicted == 0 {
		return
	}
	st.toolTokCount = 0
	for _, td := range cb.toolDefs {
		st.toolTokCount += est(td)
	}
	log.Warn().
		Int("evicted", evicted).
		Int("kept", len(cb.toolDefs)).
		Int("tool_budget", toolBudget).
		Int("kept_tool_tokens", st.toolTokCount).
		Msg("context: bounded the hydrated tool-schema preamble to the budget (evicted tools remain in the catalog for re-hydration)")
}
