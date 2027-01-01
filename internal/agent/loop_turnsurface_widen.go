// Code organization: part of package agent, split from loop_turnsurface.go by responsibility
// to honor the ~500-line cap.
package agent

import (
	"strings"

	agenttools "roboticus/internal/agent/tools"
)

// surfaceIsFrozen reports whether the pipeline installed a FROZEN persona surface this turn.
func surfaceIsFrozen(session *Session) bool {
	return session != nil && len(session.FrozenToolNames()) > 0
}

// surfaceWidenAllowed reports whether a model-initiated widen may install a wider surface
// (KOP-419).
//
// On a RANKED turn it always may. That surface came from the embedding pruner, so an absent
// tool is a pruning accident, and request_tools and the v1.3.10 auto-hydrate exist to recover
// from exactly that.
//
// On a FROZEN turn the surface is the operator's [toolset] declaration, and the rendered tool
// block is the KV prefix llama.cpp reuses across turns. A widen costs about 44s of re-prefill
// for 5.8k tokens on the test host AND overrides what OS.toml chose to expose. pinToolForPhase
// already forbids the FRAMEWORK to append to a frozen surface, on that same reasoning. A
// model-initiated widen is the same act with a weaker warrant, so it obeys the same rule.
//
// Without this the freeze was unenforceable rather than merely leaky. The catalog band is the
// WHOLE registry (tools.StableToolCatalog), and auto-hydrate admits any catalog tool the model
// names directly, so every frozen surface could be widened to anything the registry holds.
//
// The operator keeps the switch, and needs no new setting for it: request_tools ON the frozen
// surface means "this persona may widen itself", and its absence means "this surface is what I
// declared". The pipeline stopped forcing request_tools onto the persona floor so that the
// absence is real (see personaFloor in internal/pipeline).
//
// This does NOT gate the yield-resume path. That widen is authority-derived: an operator
// approved the call, and the approval outranks the persona declaration.
func surfaceWidenAllowed(session *Session) bool {
	if session == nil {
		return false
	}
	if !surfaceIsFrozen(session) {
		return true
	}
	for _, n := range session.FrozenToolNames() {
		if strings.EqualFold(strings.TrimSpace(n), agenttools.RequestToolsName) {
			return true
		}
	}
	return false
}

// SurfaceWidenAllowed is surfaceWidenAllowed for callers outside package agent. The daemon prompt
// build uses it to drop the discovery orders from ## Tool Use on a surface that cannot widen.
func SurfaceWidenAllowed(session *Session) bool { return surfaceWidenAllowed(session) }
