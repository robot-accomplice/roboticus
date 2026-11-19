// Code organization: part of package pipeline, split from turn_policy.go (~500-line cap).
package pipeline

import (
	"context"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
	"sort"
	"strings"
)

// MandatoryFloorProvider is the optional interface a ToolPruner implements to
// supply the HARD tool-surface floor: tool defs that must be present on EVERY
// turn regardless of envelope, policy, lightweight surface, focused profile,
// MaxTools truncation, or read-only confinement. Unlike the operator-configurable
// AlwaysIncluder pins, this floor is unconditional and not config-dependent — it
// is the firm operator invariant that request_tools (the surface-widen escape
// hatch) and recall_memory (the agent's own memory) are never prunable. Denying
// request_tools makes a starved surface unrecoverable; pruning recall_memory
// loses the agent its memory mid-task. See applyToolPolicy / ensureFloorPresent.
type MandatoryFloorProvider interface {
	MandatoryFloorDefs() []llm.ToolDef
}

// mandatoryFloorDefs returns the hard floor the pruner declares, or nil.
func mandatoryFloorDefs(pruner ToolPruner) []llm.ToolDef {
	if fp, ok := pruner.(MandatoryFloorProvider); ok {
		return fp.MandatoryFloorDefs()
	}
	return nil
}

// CohesionProvider is the optional interface a ToolPruner implements to supply capability-cohesion
// additions: tool defs that MUST accompany a related tool already on the surface because the
// capability is only coherent as a whole set. The native browser working set is the motivating case:
// you cannot browser_click a page you were never given browser_read_page to observe, and navigate
// alone forces URL-guessing. Applied past the MaxTools cap like the mandatory floor, so the framework
// delivers a supplied capability whole rather than as a prunable fragment the model must reassemble
// via request_tools (a call weaker local models do not reliably make).
type CohesionProvider interface {
	CohesionDefs(selectedNames []string) []llm.ToolDef
}

// cohesionDefs asks the pruner for cohesion additions given the currently-selected surface, or nil.
func cohesionDefs(pruner ToolPruner, selected []llm.ToolDef) []llm.ToolDef {
	cp, ok := pruner.(CohesionProvider)
	if !ok {
		return nil
	}
	names := make([]string, 0, len(selected))
	for _, d := range selected {
		names = append(names, d.Function.Name)
	}
	return cp.CohesionDefs(names)
}

// ensureFloorPresent appends any floor tool def missing from defs. Runs as the
// final step of every applyToolPolicy path (after filtering, truncation, and the
// read-only filter) so the floor is guaranteed regardless of how the surface was
// shaped — the floor overrides the MaxTools cap and read-only confinement, the
// same way operator pins do.
func ensureFloorPresent(defs, floor []llm.ToolDef) []llm.ToolDef {
	if len(floor) == 0 {
		return defs
	}
	present := make(map[string]struct{}, len(defs))
	for _, d := range defs {
		present[strings.ToLower(strings.TrimSpace(d.Function.Name))] = struct{}{}
	}
	for _, f := range floor {
		name := strings.ToLower(strings.TrimSpace(f.Function.Name))
		if name == "" {
			continue
		}
		if _, ok := present[name]; !ok {
			defs = append(defs, f)
			present[name] = struct{}{}
		}
	}
	return defs
}

func (p TurnEnvelopePolicy) applyToolPolicy(ctx context.Context, session *Session, pruner ToolPruner) (agenttools.ToolSearchStats, error) {
	if session == nil {
		return agenttools.ToolSearchStats{}, nil
	}
	floor := mandatoryFloorDefs(pruner)
	if p.LightweightToolSurface && p.MaxTools == 0 {
		// Even a lightweight (no-tools) surface keeps the mandatory floor — the
		// operator invariant overrides the lightweight intent.
		session.SetSelectedToolDefs(ensureFloorPresent(nil, floor))
		return agenttools.ToolSearchStats{
			CandidatesSelected: len(floor),
			EmbeddingStatus:    "policy_lightweight",
		}, nil
	}
	pinSet := pinSetFromPruner(pruner, session)
	// A capped light surface is still ranked by the pruner (the embedder). Only
	// with no pruner at all does it fall back to the floor.
	if p.LightweightToolSurface && pruner == nil {
		session.SetSelectedToolDefs(ensureFloorPresent(nil, floor))
		return agenttools.ToolSearchStats{
			CandidatesSelected: len(floor),
			EmbeddingStatus:    "policy_lightweight",
		}, nil
	}
	if pruner == nil {
		return agenttools.ToolSearchStats{}, nil
	}
	defs, stats, err := pruner.PruneTools(ctx, session)
	if err != nil {
		return stats, err
	}

	var filtered int
	if p.ToolProfile == ToolProfileFocusedWebRead {
		defs, filtered = filterToolDefsForFocusedWebRead(defs, pinSet)
	} else {
		defs, filtered = filterToolDefsForPolicy(defs, p, pinSet)
	}
	if filtered > 0 {
		stats.CandidatesPruned += filtered
	}
	stats.CandidatesSelected = len(defs)
	if p.MaxTools > 0 && len(defs) > p.MaxTools {
		defs = truncateRespectingPins(defs, p.MaxTools, pinSet)
		if dropped := stats.CandidatesSelected - len(defs); dropped > 0 {
			stats.CandidatesPruned += dropped
		}
		stats.CandidatesSelected = len(defs)
	}
	if session.ReadOnlyToolSurface() {
		var dropped int
		if defs, dropped = filterReadOnlyToolDefs(defs); dropped > 0 {
			stats.CandidatesPruned += dropped
			stats.CandidatesSelected = len(defs)
		}
	}
	// Final guarantee: the mandatory floor (request_tools, recall_memory) is
	// present regardless of how filtering, truncation, or read-only confinement
	// shaped the surface. It overrides the MaxTools cap and read-only filter, the
	// same way operator pins do.
	defs = ensureFloorPresent(defs, floor)
	// Capability cohesion: a framework-supplied capability that is only coherent as a set (the native
	// browser working set) travels whole, past the MaxTools cap and the focused-web-read filter, so the
	// model is never handed a fragment (navigate without read_page) it must reassemble via request_tools.
	// Same append-if-missing, override-the-cap semantics as the mandatory floor.
	defs = ensureFloorPresent(defs, cohesionDefs(pruner, defs))
	stats.CandidatesSelected = len(defs)
	session.SetSelectedToolDefs(defs)
	return stats, nil
}

func filterToolDefsForFocusedWebRead(defs []llm.ToolDef, pinSet map[string]struct{}) ([]llm.ToolDef, int) {
	if len(defs) == 0 {
		return defs, 0
	}
	filtered := make([]llm.ToolDef, 0, len(defs))
	removed := 0
	for _, def := range defs {
		// Keep web-read tools plus the request_tools hydration bootstrap. The
		// focused profile deliberately drops memory/runtime-context, but
		// request_tools must survive (the always-native floor invariant): without
		// it the model can navigate (browser_navigate is web-read) yet can never
		// load the execution tools an interactive web task needs (browser_click is
		// not web-read), since request_tools is the only path to them.
		name := strings.ToLower(strings.TrimSpace(def.Function.Name))
		// A PIN survives relevance filtering, which is the entire point of pinning: the caller has
		// already decided this turn REQUIRES the capability. This filter took no pinSet while its
		// sibling filterToolDefsForPolicy receives one from the same call site, so a pinned
		// write_file was added by the pruner and stripped here moments later -- leaving a workflow
		// surface of thirteen read/actuate tools with nothing able to persist (2026-08-10).
		if _, pinned := pinSet[def.Function.Name]; pinned {
			filtered = append(filtered, def)
			continue
		}
		if name == "request_tools" || agenttools.OperationClassForName(def.Function.Name) == agenttools.OperationWebRead {
			filtered = append(filtered, def)
			continue
		}
		removed++
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		return toolPriorityForPolicy(filtered[i].Function.Name, TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedWebRead}) <
			toolPriorityForPolicy(filtered[j].Function.Name, TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedWebRead})
	})
	return filtered, removed
}

func pinSetFromPruner(pruner ToolPruner, session *Session) map[string]struct{} {
	pinned := make(map[string]struct{})
	if includer, ok := pruner.(AlwaysIncluder); ok {
		for _, raw := range includer.AlwaysIncluded(session) {
			name := strings.ToLower(strings.TrimSpace(raw))
			if name != "" {
				pinned[name] = struct{}{}
			}
		}
	}
	return pinned
}

// truncateRespectingPins keeps the first MaxTools entries while ensuring
// every pinned name that survived policy filtering remains in the result.
// The pruner already ordered pins ahead of unpinned tools, but a downstream
// re-sort (toolPriorityForPolicy) can interleave them. Pinned names that
// fall outside the head of the slice replace the lowest-priority unpinned
// tail entries.
func truncateRespectingPins(defs []llm.ToolDef, maxTools int, pinSet map[string]struct{}) []llm.ToolDef {
	if maxTools <= 0 || len(defs) <= maxTools {
		return defs
	}
	if len(pinSet) == 0 {
		return defs[:maxTools]
	}

	head := append([]llm.ToolDef(nil), defs[:maxTools]...)
	headHasPin := func(name string) bool {
		for _, def := range head {
			if strings.EqualFold(strings.TrimSpace(def.Function.Name), name) {
				return true
			}
		}
		return false
	}

	for _, def := range defs[maxTools:] {
		name := strings.ToLower(strings.TrimSpace(def.Function.Name))
		if name == "" {
			continue
		}
		if _, pinned := pinSet[name]; !pinned {
			continue
		}
		if headHasPin(name) {
			continue
		}
		// Replace the last non-pinned slot in the head with the pinned tool.
		replaced := false
		for i := len(head) - 1; i >= 0; i-- {
			candidate := strings.ToLower(strings.TrimSpace(head[i].Function.Name))
			if _, isPin := pinSet[candidate]; isPin {
				continue
			}
			head[i] = def
			replaced = true
			break
		}
		if !replaced {
			// All head slots are already pinned; widen the surface so the
			// pin is preserved rather than silently dropped. This is
			// preferable to violating pin semantics.
			head = append(head, def)
		}
	}
	return head
}

func filterToolDefsForPolicy(defs []llm.ToolDef, policy TurnEnvelopePolicy, pinSet map[string]struct{}) ([]llm.ToolDef, int) {
	if len(defs) == 0 {
		return defs, 0
	}

	filtered := make([]llm.ToolDef, 0, len(defs))
	removed := 0
	for _, def := range defs {
		name := strings.TrimSpace(def.Function.Name)
		lower := strings.ToLower(name)
		_, pinned := pinSet[lower]
		if name == "" {
			filtered = append(filtered, def)
			continue
		}
		// request_tools is the universal catalog-hydration bootstrap: every
		// focused profile exposes a tool catalog, so request_tools must always
		// survive (mirrors the focused-web-read invariant). Without it the model
		// can see catalog tools but can never load them.
		if lower == "request_tools" {
			filtered = append(filtered, def)
			continue
		}
		// Authority-layer mutation is the one admission rule that overrides
		// pinning: if the operator pinned an authority-mutating tool on a
		// turn that explicitly does not allow it, the pin loses. Everything
		// else respects the pin.
		if policy.RequireArtifactWrite && !policy.AllowAuthorityMutation && agenttools.MutatesAuthorityLayer(name) {
			removed++
			continue
		}
		// A widened surface recovers the model's blocked NON-authority tool need; it
		// must not newly admit an authority-mutating tool the focused envelope withheld
		// (the model never reached for authority mutation). Dropping the focused profile
		// to admit the blocked tool must not also lift the authority confinement (ABORT
		// v1.3.5 finding 2). Pins do not override this — it is a security boundary.
		if policy.WidenedSurface && agenttools.MutatesAuthorityLayer(name) {
			removed++
			continue
		}
		if policy.RequireArtifactWrite && policy.ToolProfile == ToolProfileFocusedAnalysisAuthoring &&
			agenttools.OperationClassForName(name) == agenttools.OperationExecution {
			removed++
			continue
		}
		if policy.ToolProfile != ToolProfileDefault &&
			!policy.AllowRetrieval &&
			agenttools.OperationClassForName(name) == agenttools.OperationMemoryRead {
			removed++
			continue
		}
		if policy.ToolProfile == ToolProfileFocusedToolDemonstration && !toolAllowedForPolicy(name, policy) {
			removed++
			continue
		}
		if !toolAllowedForPolicy(name, policy) && !pinned {
			removed++
			continue
		}
		filtered = append(filtered, def)
	}

	if !policy.RequireArtifactWrite && policy.ToolProfile == ToolProfileDefault {
		return filtered, removed
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		return toolPriorityForPolicy(filtered[i].Function.Name, policy) < toolPriorityForPolicy(filtered[j].Function.Name, policy)
	})
	return filtered, removed
}
