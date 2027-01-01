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
// overlayTokens is counted alongside the system prompt and memory because it is preamble too: a
// trailing brief the turn did not choose. Omitting it (as this function did until turn 3c28a7a0)
// left the reserve nominally intact while the overlay spent it, so tools were never evicted and
// the conversation floor was breached silently.
func toolPreambleBudget(budget, sysTokens, memTokens, overlayTokens int) int {
	if b := budget - sysTokens - memTokens - overlayTokens - conversationFloor(budget); b > 0 {
		return b
	}
	return 0
}

// conversationFloor is the share of the input budget reserved for the turn's OWN history and
// current-turn evidence, and the one quantity every preamble component is measured against. It is
// named rather than inlined because three call sites need the same number, and three call sites
// each deriving "how much room is there" independently is exactly how the floor was lost.
func conversationFloor(budget int) int { return budget / toolPreambleReserveDivisor }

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
	// The floor is kept unconditionally; only non-floor tools compete for what budget
	// remains after the floor is reserved. Select non-floor TAIL-first (most-recently
	// added win): the tool the model just hydrated is appended last, so evicting it
	// would break a mid-turn request_tools -> use plan. Earlier tools (embedding-ranked
	// and re-hydratable via the catalog) are dropped first.
	nonFloorRemaining := tokenBudget - floorCost
	keepNonFloor := make([]bool, len(defs))
	for i := len(defs) - 1; i >= 0; i-- {
		if _, isFloor := floor[defs[i].Function.Name]; isFloor {
			continue
		}
		if c := estimate(defs[i]); c <= nonFloorRemaining {
			keepNonFloor[i] = true
			nonFloorRemaining -= c
		}
	}
	// Emit in ORIGINAL order (KV-cache-prefix stability): floor always, non-floor
	// only where the tail-first pass kept it.
	kept = make([]llm.ToolDef, 0, len(defs))
	for i, d := range defs {
		if _, isFloor := floor[d.Function.Name]; isFloor {
			kept = append(kept, d)
			continue
		}
		if keepNonFloor[i] {
			kept = append(kept, d)
		}
	}
	return kept, len(defs) - len(kept)
}

// schemaEstimateFudgePct inflates the raw chars/4 tool-schema estimate to cover the
// chat template's per-tool JSON envelope/delimiter overhead that chars/4 misses
// (~10-20% on schema-dense tools). The backstop's overflow guarantee must survive
// that overhead on small-ctx hosts where the absolute headroom below n_ctx is thin.
const schemaEstimateFudgePct = 115

// fudgeSchemaEstimate applies the template-overhead safety margin to a raw estimate.
func fudgeSchemaEstimate(raw int) int { return raw * schemaEstimateFudgePct / 100 }

// rawToolSchemaTokens is the raw (unfudged) chars/4 estimate of a tool's rendered
// schema, matching the accounting loop in injectPreamble.
func (cb *ContextBuilder) rawToolSchemaTokens(td llm.ToolDef) int {
	return cb.estimateTokens(td.Function.Name + td.Function.Description + string(td.Function.Parameters))
}

// boundToolPreamble is the single wiring point of the context-overflow backstop:
// injectPreamble calls it after accounting the (unbounded) hydrated tool schemas. It
// caps cb.toolDefs to toolPreambleBudget via boundToolDefsToBudget, recomputes the
// tool token count from the kept set, and logs any eviction (fail-loud). No-op when
// the tools already fit.
func (cb *ContextBuilder) boundToolPreamble(st *buildState) {
	toolBudget := toolPreambleBudget(st.budget, st.sysTokCount, st.memTokCount, st.overlayTokCount)
	// The eviction DECISION uses the fudged estimate (template-overhead margin); the
	// accounting stays raw. Sum the fudged tool cost — injectPreamble's loop totalled
	// the raw estimate, which undercounts the on-the-wire schemas.
	decide := func(td llm.ToolDef) int { return fudgeSchemaEstimate(cb.rawToolSchemaTokens(td)) }
	fudgedTotal := 0
	for _, td := range cb.toolDefs {
		fudgedTotal += decide(td)
	}
	if fudgedTotal <= toolBudget {
		return
	}
	floor := make(map[string]struct{})
	for _, n := range agenttools.MandatoryToolFloor() {
		floor[n] = struct{}{}
	}
	// Widen the floor by the FROZEN persona surface (KOP-419). The freeze keeps the
	// rendered tool prefix byte-identical turn to turn so llama.cpp can reuse the KV
	// cache; an evictor that cuts one of those schemas changes the prefix and clears
	// the very cache the freeze was added to preserve, which costs a full re-prefill
	// (measured at about 44s for 5.8k tokens on the test host). So the frozen set is
	// protected exactly as the mandatory floor is, and the squeeze lands on the memory
	// bands (yieldMemoryToConversationFloor) and the capped trailing overlay instead. The
	// accepted consequence, that the assembled prompt
	// may then exceed the model's real n_ctx, is the same trade boundToolDefsToBudget
	// already documents for the mandatory floor.
	//
	// Only NAMED tools are protected. A tool the model hydrated mid-turn via
	// request_tools is not in the frozen set and stays evictable, so the overflow
	// backstop still bounds what the turn adds.
	frozenProtected := 0
	for _, n := range cb.frozenToolNames {
		if _, already := floor[n]; already {
			continue
		}
		floor[n] = struct{}{}
		frozenProtected++
	}
	// Protected cost measured with the SAME estimator the eviction decision uses, so
	// "the protected set alone is over budget" is a statement about the decision that
	// was actually made and not about a second, differently-fudged number.
	protectedCost := 0
	for _, td := range cb.toolDefs {
		if _, isFloor := floor[td.Function.Name]; isFloor {
			protectedCost += decide(td)
		}
	}
	var evicted int
	if cb.toolDefs, evicted = boundToolDefsToBudget(cb.toolDefs, floor, toolBudget, decide); evicted == 0 {
		// Still record when the protected set alone blew the budget. This is the
		// frozen-set decision's accepted cost ACTUALLY being paid, and nothing else
		// observes it: with every tool protected there is no eviction to warn about, so
		// without this the turn would silently ship a prompt over the model's n_ctx.
		if protectedCost > toolBudget {
			cb.recordToolEviction(toolEvictionFacts{
				ToolBudget:      toolBudget,
				Kept:            len(cb.toolDefs),
				KeptToolTokens:  st.toolTokCount,
				FrozenProtected: frozenProtected,
				ProtectedCost:   protectedCost,
			})
		}
		return
	}
	// Recompute st.toolTokCount from the kept set with the RAW estimate (accounting
	// convention; the fudge is only the eviction decision's safety margin).
	st.toolTokCount = 0
	for _, td := range cb.toolDefs {
		st.toolTokCount += cb.rawToolSchemaTokens(td)
	}
	cb.recordToolEviction(toolEvictionFacts{
		Evicted:         evicted,
		ToolBudget:      toolBudget,
		Kept:            len(cb.toolDefs),
		KeptToolTokens:  st.toolTokCount,
		FrozenProtected: frozenProtected,
		ProtectedCost:   protectedCost,
	})
	log.Warn().
		Int("evicted", evicted).
		Int("kept", len(cb.toolDefs)).
		Int("tool_budget", toolBudget).
		Int("kept_tool_tokens", st.toolTokCount).
		Int("frozen_protected", frozenProtected).
		Msg("context: bounded the hydrated tool-schema preamble to the budget (evicted tools remain in the catalog for re-hydration)")
}

// toolEvictionFacts is what the tool-schema backstop did on the most recent build.
// It exists because boundToolPreamble runs with no context.Context and so cannot
// reach an InferenceObserver to record the event where the decision is made; see the
// ContextBuilder.toolEviction field doc.
type toolEvictionFacts struct {
	// Evicted is how many tools the backstop cut. ZERO with a non-zero ProtectedCost
	// over ToolBudget means the opposite outcome: nothing could be cut because the
	// protected set covered everything, so the prompt ships over budget.
	Evicted int
	// ToolBudget is what the tool schemas were allowed, after the system prompt,
	// memory and the trailing overlay took their share.
	ToolBudget int
	// Kept and KeptToolTokens describe the surviving surface. KeptToolTokens is the
	// RAW estimate (the accounting convention), not the fudged decision estimate.
	Kept           int
	KeptToolTokens int
	// FrozenProtected is how many tools the FROZEN persona set added to the eviction
	// floor beyond the mandatory floor. It is what distinguishes a normal
	// hydration-driven eviction from the frozen-set decision's accepted cost.
	FrozenProtected int
	// ProtectedCost is the fudged cost of the whole protected set (mandatory floor
	// plus frozen). ProtectedCost > ToolBudget is the over-n_ctx condition.
	ProtectedCost int
}

// recordToolEviction parks the backstop's facts for the turn diagnostics to pick up.
// The most recent build wins: a later build's facts replace an unread earlier set,
// so the event describes the request that actually shipped.
func (cb *ContextBuilder) recordToolEviction(f toolEvictionFacts) {
	cb.toolEvictionMu.Lock()
	defer cb.toolEvictionMu.Unlock()
	cb.toolEviction = &f
}

// consumeToolEviction takes the parked backstop facts, clearing them, so one
// eviction is recorded once however many ReAct think passes follow it.
func (cb *ContextBuilder) consumeToolEviction() (toolEvictionFacts, bool) {
	if cb == nil {
		return toolEvictionFacts{}, false
	}
	cb.toolEvictionMu.Lock()
	defer cb.toolEvictionMu.Unlock()
	f := cb.toolEviction
	cb.toolEviction = nil
	if f == nil {
		return toolEvictionFacts{}, false
	}
	return *f, true
}

// fixedHeadTokens is what every request of a turn carries before anything the turn adds: the
// system prompt and the raw tool schemas. It cannot shrink within a turn (frozen tools are never
// evicted), so a per-turn ceiling that ignores it can leave the turn no room at all.
func (cb *ContextBuilder) fixedHeadTokens() int {
	head := cb.estimateTokens(cb.systemPrompt)
	for _, td := range cb.toolDefs {
		head += cb.rawToolSchemaTokens(td)
	}
	return head
}
