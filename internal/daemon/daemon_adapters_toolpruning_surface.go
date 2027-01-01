// Code organization: the prunerAdapter's tool-surface GUARANTEE methods, split from
// daemon_adapters_toolpruning.go (~500-line cap). These four implement the pipeline provider
// interfaces that shape/guarantee the final selected surface: operator pins (AlwaysIncluder), the
// unconditional floor (MandatoryFloorProvider), capability cohesion (CohesionProvider), and the
// persona freeze (PersonaSurfaceProvider).
package daemon

import (
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

// AlwaysIncluded implements pipeline.AlwaysIncluder so the policy stage
// can preserve operator-pinned tool names through `filterToolDefsForPolicy`
// (operation-class admit list) and `MaxTools` truncation. The set is the
// same one PruneTools constructs from the session-derived overlays, so the
// pin contract observed by the agent loop matches the pin contract observed
// by the ranker.
func (a *prunerAdapter) AlwaysIncluded(sess *session.Session) []string {
	if a == nil {
		return nil
	}
	cfg := a.resolvedSearchConfig(sess)
	if len(cfg.AlwaysInclude) == 0 {
		return nil
	}
	out := make([]string, len(cfg.AlwaysInclude))
	copy(out, cfg.AlwaysInclude)
	return out
}

// MandatoryFloorDefs implements pipeline.MandatoryFloorProvider: the hard floor
// (request_tools, recall_memory) that no envelope/policy may drop, built from the
// registry so the defs carry their real schemas/descriptions. Unlike the
// operator-configurable AlwaysIncluded pins, this floor is unconditional.
func (a *prunerAdapter) MandatoryFloorDefs() []llm.ToolDef {
	if a == nil || a.tools == nil {
		return nil
	}
	floor := agenttools.MandatoryToolFloor()
	defs := make([]llm.ToolDef, 0, len(floor))
	for _, name := range floor {
		if def := a.tools.DefFor(name); def.Function.Name != "" {
			defs = append(defs, def)
		}
	}
	return defs
}

// CohesionDefs implements pipeline.CohesionProvider: when any tool from a cohesive working set
// (native browser or read-only workspace inspection) is on the selected surface, return the rest
// of that working set so the capability is delivered whole instead of forcing mid-turn
// request_tools hydrations that mutate the tool prefix and bust the KV cache.
func (a *prunerAdapter) CohesionDefs(selectedNames []string) []llm.ToolDef {
	if a == nil || a.tools == nil {
		return nil
	}
	add := make([]string, 0, 8)
	add = append(add, agenttools.BrowserCohesionSet(selectedNames)...)
	add = append(add, agenttools.WorkspaceReadCohesionSet(selectedNames)...)
	if len(add) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(add))
	defs := make([]llm.ToolDef, 0, len(add))
	for _, name := range add {
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		if def := a.tools.DefFor(name); def.Function.Name != "" {
			defs = append(defs, def)
		}
	}
	return defs
}

// PersonaSurfaceDefs returns the persona's frozen tool surface as schema defs, in the
// (group rank, name) order resolvePersonaToolSurface produced at boot (KOP-419).
//
// Nil means no freeze is configured, and the pipeline keeps the per-turn embedding
// rank. A name the registry does not provide is skipped, exactly as MandatoryFloorDefs
// skips one: the registry is the authority on what this build can actually call.
func (a *prunerAdapter) PersonaSurfaceDefs() []llm.ToolDef {
	if a == nil || a.tools == nil || len(a.personaToolNames) == 0 {
		return nil
	}
	defs := make([]llm.ToolDef, 0, len(a.personaToolNames))
	for _, name := range a.personaToolNames {
		if def := a.tools.DefFor(name); def.Function.Name != "" {
			defs = append(defs, def)
		}
	}
	return defs
}
