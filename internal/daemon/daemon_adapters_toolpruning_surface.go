// Code organization: the prunerAdapter's tool-surface GUARANTEE methods, split from
// daemon_adapters_toolpruning.go (~500-line cap). These four implement the pipeline provider
// interfaces that shape/guarantee the final selected surface: operator pins (AlwaysIncluder), the
// unconditional floor (MandatoryFloorProvider), capability cohesion (CohesionProvider), and the
// persona freeze (PersonaSurfaceProvider).
package daemon

import (
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
	"kopos/internal/session"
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

// CohesionDefs implements pipeline.CohesionProvider: when any native browser tool is on the selected
// surface, return the rest of the native browser working set (read_page/navigate/click/type) so the
// browser is delivered as a coherent capability rather than a prunable fragment. Only registered tools
// are returned (DefFor yields a zero-value def for an unregistered name, which is filtered), so a
// build/config without the browser adds nothing. Empty when no native browser tool is selected.
func (a *prunerAdapter) CohesionDefs(selectedNames []string) []llm.ToolDef {
	if a == nil || a.tools == nil {
		return nil
	}
	add := agenttools.BrowserCohesionSet(selectedNames)
	if len(add) == 0 {
		return nil
	}
	defs := make([]llm.ToolDef, 0, len(add))
	for _, name := range add {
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
