package turnpolicy

import (
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// CONFINEMENT versus RELEVANCE. The per-turn tool filter does two different jobs and they
// have opposite failure modes. A relevance rule that is too wide costs tokens. A
// confinement rule that is too wide lets a turn call a tool the envelope withheld.
//
// They were interleaved in one loop in filterToolDefsForPolicy, keyed off the same
// policy fields, so a change aimed at relevance could silently disable a confinement.
// That happened: the KOP-419 freeze cleared ToolProfile to escape the relevance
// admit-lists and took the analysis-authoring execution exclusion with it, because that
// exclusion also keys off ToolProfile.
//
// So confinement is named here, once. Both surface paths call it. The frozen persona
// path calls ONLY this: the operator declared the set, relevance is what the freeze
// exists to remove, and confinement is what it must never remove.

// ToolConfinedOutOfSurface reports whether the turn envelope forbids this tool outright,
// as opposed to merely ranking it low. Pins do not override any rule here.
func ToolConfinedOutOfSurface(name string, policy TurnEnvelopePolicy) bool {
	switch {
	// Authority-layer mutation is the one admission rule that overrides pinning: on an
	// artifact-write turn a pinned authority-mutating tool stays confined, because the
	// tool declares the operation class; the turn policy does not grant an exception.
	case policy.RequireArtifactWrite && agenttools.MutatesAuthorityLayer(name):
		return true
	// A widened surface recovers the model's blocked NON-authority tool need; it must not
	// newly admit an authority-mutating tool the focused envelope withheld (the model
	// never reached for authority mutation). Dropping the focused profile to admit the
	// blocked tool must not also lift the authority confinement (ABORT v1.3.5 finding 2).
	case policy.WidenedSurface && agenttools.MutatesAuthorityLayer(name):
		return true
	// An authoring turn writes an artifact. It does not run commands.
	case policy.RequireArtifactWrite && policy.ToolProfile == ToolProfileFocusedAnalysisAuthoring &&
		agenttools.OperationClassForName(name) == agenttools.OperationExecution:
		return true
	default:
		return false
	}
}

// ConfinesToReadOnly reports a turn whose envelope declares that it must expose no
// mutating action tool at all.
//
// A context-setting turn sets LightweightToolSurface with MaxTools 0, and its stated
// reason is confinement, not economy: "context-setting alias definition should not expose
// mutating action tools". Before KOP-419 the no-tools surface delivered that by accident,
// because it returned the mandatory floor and the floor holds no write tool. The freeze
// removed that accident, so the rule is stated directly here and enforced through the
// existing read-only filter.
func (p TurnEnvelopePolicy) ConfinesToReadOnly() bool {
	return p.LightweightToolSurface && p.MaxTools == 0
}

// FilterConfinedToolDefs applies confinement and nothing else. It is the frozen persona
// path's only filter.
func FilterConfinedToolDefs(defs []llm.ToolDef, policy TurnEnvelopePolicy) ([]llm.ToolDef, int) {
	if len(defs) == 0 {
		return defs, 0
	}
	kept := make([]llm.ToolDef, 0, len(defs))
	removed := 0
	for _, def := range defs {
		name := strings.TrimSpace(def.Function.Name)
		// request_tools is the universal catalog-hydration bootstrap and survives every
		// filter (mirrors the focused-web-read invariant).
		if name != "" && !strings.EqualFold(name, "request_tools") &&
			ToolConfinedOutOfSurface(name, policy) {
			removed++
			continue
		}
		kept = append(kept, def)
	}
	return kept, removed
}
