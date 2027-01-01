// Code organization: the autonomic (diagnostics-driven) self-healing logic, kept pure
// and I/O-free here so the CONCLUDE + RECOMMEND rules are deterministically table-testable;
// the domain wiring (reading turn_diagnostics, applying the config repair) lives separately.
package mechanic

import (
	"fmt"

	"roboticus/internal/core"
)

// Autonomic self-healing thresholds. Central named constants (no magic numbers), tuned
// conservative on purpose: the mechanic must only conclude a SUSTAINED problem from the
// framework's own recorded diagnoses, never act on a transient blip.
const (
	// autonomicMinSaturatedTurns is how many recent turns must have recorded resource
	// instability (turn_diagnostics.primary_diagnosis) before the mechanic concludes a
	// sustained memory-pressure problem. One bad turn is noise; a run of them is a signal.
	autonomicMinSaturatedTurns = 3
	// autonomicSwapSaturationPercent is the swap-in-use level that corroborates memory
	// saturation. Any sustained swap use during local inference means the model plus its
	// KV cache no longer fit RAM; this threshold keeps incidental swap from triggering.
	autonomicSwapSaturationPercent = 25.0
)

// ResourceDiagnosis is one recent turn's already-parsed resource signal, decoupled from
// the turn_diagnostics row shape and the diagnosis string literal so the conclusion logic
// stays pure and table-testable. ResourceInstability is true when the turn's recorded
// primary_diagnosis is the resource-instability conclusion (the domain maps the string).
type ResourceDiagnosis struct {
	ResourceInstability bool
	SwapUsedPercent     float64
}

// CtxReductionRecommendation is the mechanic's CONCLUDE + RECOMMEND output for the
// memory-pressure case: a bounded, reversible ctx_size reduction plus the evidence that
// justifies it. A nil recommendation means no actionable conclusion (the healthy default).
type CtxReductionRecommendation struct {
	// Conclusion is the operator-facing statement of what the recorded state shows.
	Conclusion string
	// ReasonCode is the stable machine tag for the conclusion (for recommendations + logs).
	ReasonCode string
	// Evidence cites the recorded facts the conclusion rests on (Rule 17: from state, not plausibility).
	Evidence string
	// CurrentCtxSize is the effective context window today; ProposedCtxSize is the
	// bounded one-step reduction the repair would apply.
	CurrentCtxSize  int
	ProposedCtxSize int
}

// autonomicMemorySaturationReason is the stable reason code for the memory-saturation
// conclusion, shared by the recommendation and the applied-repair audit.
const autonomicMemorySaturationReason = "local_chat_host_memory_saturation"

// concludeMemoryPressure is the deterministic CONCLUDE + RECOMMEND rule for the local
// chat host swap-thrash case: it aggregates the framework's OWN recorded per-turn
// diagnoses (not a fresh judgment) and, when at least autonomicMinSaturatedTurns recent
// turns recorded resource instability AND swap was sustained above the saturation
// threshold, concludes the current context window no longer fits available RAM and
// recommends reducing ctx_size by one KV-cache step (floored), shrinking the per-turn
// KV-cache footprint. Returns nil when the pattern is absent or the window is already at
// the floor (reducing further would 400 real turns — never trade OOM for un-answerable).
func concludeMemoryPressure(diags []ResourceDiagnosis, currentEffectiveCtxSize int) *CtxReductionRecommendation {
	if currentEffectiveCtxSize <= core.LocalChatHostCtxFloor {
		return nil
	}
	var unstable int
	var maxSwap float64
	for _, d := range diags {
		if d.ResourceInstability {
			unstable++
		}
		if d.SwapUsedPercent > maxSwap {
			maxSwap = d.SwapUsedPercent
		}
	}
	if unstable < autonomicMinSaturatedTurns || maxSwap < autonomicSwapSaturationPercent {
		return nil
	}
	proposed := currentEffectiveCtxSize - core.LocalChatHostCtxStep
	if proposed < core.LocalChatHostCtxFloor {
		proposed = core.LocalChatHostCtxFloor
	}
	return &CtxReductionRecommendation{
		Conclusion:      "the bundled chat host is swap-thrashing: its context window no longer fits available RAM",
		ReasonCode:      autonomicMemorySaturationReason,
		Evidence:        fmt.Sprintf("%d recent turns recorded resource instability; swap reached %.0f%%", unstable, maxSwap),
		CurrentCtxSize:  currentEffectiveCtxSize,
		ProposedCtxSize: proposed,
	}
}
