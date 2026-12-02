// Code organization: part of package pipeline, split from turn_policy.go (~500-line cap).
package pipeline

import (
	"context"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
	"kopos/internal/pipeline/turnpolicy"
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

// PersonaSurfaceProvider is the optional interface a ToolPruner implements to supply
// the persona's FROZEN tool surface (KOP-419): the fixed set of tool defs a deployment
// declares in OS.toml [toolset], resolved once at boot and identical on every turn.
//
// It exists for two reasons, and the second is the one that makes it a correctness fix
// and not only a latency lever:
//
//  1. The rendered tool schemas are the first bytes of the prompt. A per-turn
//     embedding rank changes them, which clears the llama.cpp prefix cache and makes
//     the whole prompt prefill again.
//  2. A ranked surface can silently omit a tool the persona needs. A personal
//     assistant that cannot see slack_post_message cannot post to Slack, however the
//     user phrases the request.
//
// Nil or empty means no freeze is configured, and the pipeline keeps the per-turn rank.
// The freeze is opt-in by deployment: the group table encodes an assistant persona, and
// the engine must not impose that on a persona it knows nothing about.
type PersonaSurfaceProvider interface {
	PersonaSurfaceDefs() []llm.ToolDef
}

// personaSurfaceDefs returns the frozen persona surface the pruner declares, or nil.
func personaSurfaceDefs(pruner ToolPruner) []llm.ToolDef {
	if pp, ok := pruner.(PersonaSurfaceProvider); ok {
		return pp.PersonaSurfaceDefs()
	}
	return nil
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

func applyToolPolicy(ctx context.Context, p turnpolicy.TurnEnvelopePolicy, session *Session, pruner ToolPruner) (agenttools.ToolSearchStats, error) {
	if session == nil {
		return agenttools.ToolSearchStats{}, nil
	}
	floor := mandatoryFloorDefs(pruner)
	// The persona surface is resolved ONCE, here, and it decides the whole function.
	// There is exactly one tool-surface resolution path: frozen when the operator
	// declared a persona, ranked when they did not.
	//
	// MEASURED on loyd against llama-server, kopos out of the path. Two requests whose
	// messages were byte-identical and whose `tools` arrays differed by one entry: the
	// second reused cache_n=0 of 87 prompt tokens. Tool schemas render at the HEAD of the
	// prompt, so ANY membership change re-prefills everything. Not partial reuse. Zero.
	//
	// So a per-turn narrowing must never override the freeze. A turn classified
	// conversational used to collapse the surface to the 3-tool floor and the next turn
	// restored it, re-prefilling TWICE per exchange: ~70s on a ~4k token prefix at the
	// measured 58 tok/s. It saves a few hundred tokens of schema and spends thousands
	// re-reading the prompt around it.
	persona := personaSurfaceDefs(pruner)
	lightweightOnly := p.LightweightToolSurface && (p.MaxTools == 0 || pruner == nil)
	if len(persona) == 0 && lightweightOnly {
		// Even a lightweight (no-tools) surface keeps the mandatory floor — the
		// operator invariant overrides the lightweight intent.
		session.SetSelectedToolDefs(ensureFloorPresent(nil, floor))
		return agenttools.ToolSearchStats{
			CandidatesSelected: len(floor),
			EmbeddingStatus:    "policy_lightweight",
		}, nil
	}
	pinSet := pinSetFromPruner(pruner, session)
	if pruner == nil {
		return agenttools.ToolSearchStats{}, nil
	}
	defs, stats, err := pruner.PruneTools(ctx, session)
	if err != nil {
		return stats, err
	}
	// Persona freeze (KOP-419). PruneTools above still had to run: it is what renders
	// the session's tool catalog, and without the catalog request_tools has no index to
	// widen from. Its RANKED defs are then discarded, because a rank that changes with
	// the user's wording also changes the first bytes of the prompt and clears the
	// llama.cpp prefix cache every turn.
	//
	// No per-turn profile overrides this. LightweightToolSurface and the focused-web-read
	// profile both narrow ONE turn's surface, and the measurement above shows what that
	// costs: the narrowed turn re-prefills, and so does the turn after it. The freeze is
	// the operator's declared set and it is the only set.
	if len(persona) > 0 {
		return applyPersonaToolPolicy(p, session, pruner, persona, floor, stats), nil
	}

	var filtered int
	if p.ToolProfile == turnpolicy.ToolProfileFocusedWebRead {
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
		return turnpolicy.ToolPriorityForPolicy(filtered[i].Function.Name, turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedWebRead}) <
			turnpolicy.ToolPriorityForPolicy(filtered[j].Function.Name, turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedWebRead})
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
// re-sort (ToolPriorityForPolicy) can interleave them. Pinned names that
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

func filterToolDefsForPolicy(defs []llm.ToolDef, policy turnpolicy.TurnEnvelopePolicy, pinSet map[string]struct{}) ([]llm.ToolDef, int) {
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
		// Confinement runs first and ignores pins. It is defined once, in
		// turn_policy_confinement.go, because the frozen persona path must apply the
		// same rules without the relevance admit-lists below.
		if turnpolicy.ToolConfinedOutOfSurface(name, policy) {
			removed++
			continue
		}
		if policy.ToolProfile != turnpolicy.ToolProfileDefault &&
			!policy.AllowRetrieval &&
			agenttools.OperationClassForName(name) == agenttools.OperationMemoryRead {
			removed++
			continue
		}
		if !turnpolicy.ToolAllowedForPolicy(name, policy) && !pinned {
			removed++
			continue
		}
		filtered = append(filtered, def)
	}

	if !policy.RequireArtifactWrite && policy.ToolProfile == turnpolicy.ToolProfileDefault {
		return filtered, removed
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		return turnpolicy.ToolPriorityForPolicy(filtered[i].Function.Name, policy) < turnpolicy.ToolPriorityForPolicy(filtered[j].Function.Name, policy)
	})
	return filtered, removed
}

// personaFloor is the mandatory floor with request_tools removed, for the FROZEN persona
// path only (KOP-419).
//
// The floor's own rationale is about PRUNER starvation: denying request_tools makes a
// STARVED surface unrecoverable. A frozen surface is not starved. It is the operator's
// OS.toml [toolset] declaration, so an absent tool is a configuration fact rather than a
// pruning accident, which is already how pinToolForPhase treats the framework side.
//
// Forcing request_tools on made the freeze unenforceable, not merely leaky. The agent
// loop's hydration paths widen the surface from the catalog band, the catalog band is the
// WHOLE registry, and the widened set is what the next think pass renders. Every frozen
// surface could therefore become any surface, and the freeze held only until the model
// asked.
//
// The operator keeps the switch and needs no new setting for it. request_tools named in
// [toolset] is already in defs, and ensureFloorPresent only appends what is missing, so
// that persona still gets it and still widens. An operator who did not name it gets the
// surface they declared. recall_memory stays on the floor unconditionally: it reads
// memory and does not mutate the surface.
//
// search_capabilities (KOP-407) leaves with request_tools for the same reason: its
// matches point the model at tools to load, and a frozen surface cannot load them.
// An operator who wants it names the tool_discovery group, which carries both.
func personaFloor(floor []llm.ToolDef) []llm.ToolDef {
	out := make([]llm.ToolDef, 0, len(floor))
	for _, f := range floor {
		name := strings.TrimSpace(f.Function.Name)
		if strings.EqualFold(name, agenttools.RequestToolsName) ||
			strings.EqualFold(name, agenttools.SearchCapabilitiesName) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// applyPersonaToolPolicy shapes and installs the FROZEN persona surface (KOP-419).
//
// It runs the same security and admission filters the ranked path runs, in the same
// order, and differs from it in exactly two ways:
//
//   - MaxTools is NOT applied. The cap exists to bound a ranked surface whose size the
//     operator never chose. The persona set IS the operator's choice, and truncating it
//     would both reintroduce turn-to-turn variation and drop the tool the persona was
//     configured to have. An oversized persona set is a configuration error to fix in
//     OS.toml, not something to silently cut here.
//   - The surface is re-sorted into the persona's (group rank, name) order as the LAST
//     step. filterToolDefsForPolicy re-sorts by policy priority on any non-default
//     envelope, and the floor and cohesion appends land at the tail. The same tool set
//     in a different order is a different byte sequence, and clears the prefix cache
//     exactly as a membership change would.
func applyPersonaToolPolicy(
	p turnpolicy.TurnEnvelopePolicy,
	session *Session,
	pruner ToolPruner,
	persona []llm.ToolDef,
	floor []llm.ToolDef,
	stats agenttools.ToolSearchStats,
) agenttools.ToolSearchStats {
	// CONFINEMENT ONLY. The relevance admit-lists are the last of the per-turn narrowings
	// applyToolPolicy describes: left in, the freeze ran and the profile admit-list then
	// cut the frozen set back to 2 tools, so the prefix moved anyway.
	//
	// They are skipped by calling the confinement filter directly, NOT by clearing
	// ToolProfile. Clearing it also disabled the analysis-authoring execution exclusion,
	// which keys off the same field. See turn_policy_confinement.go.
	defs, filtered := turnpolicy.FilterConfinedToolDefs(persona, p)
	if filtered > 0 {
		stats.CandidatesPruned += filtered
	}
	if session.ReadOnlyToolSurface() || p.ConfinesToReadOnly() {
		var dropped int
		if defs, dropped = filterReadOnlyToolDefs(defs); dropped > 0 {
			stats.CandidatesPruned += dropped
		}
	}
	defs = ensureFloorPresent(defs, personaFloor(floor))
	defs = ensureFloorPresent(defs, cohesionDefs(pruner, defs))
	defs = sortByPersonaOrder(defs, persona)
	stats.CandidatesSelected = len(defs)
	stats.EmbeddingStatus = "persona_frozen"
	session.SetSelectedToolDefs(defs)
	// Record the frozen surface by NAME so the context builder's budget evictor
	// cannot cut one of these tools (KOP-419). The whole installed set is frozen,
	// not just the persona's own list: the floor and cohesion additions are part of
	// the same rendered prefix, and dropping one changes the same bytes. Names, not
	// a bool, so a mid-turn request_tools hydration stays evictable and the overflow
	// backstop keeps working on what the turn adds.
	frozen := make([]string, 0, len(defs))
	for _, d := range defs {
		frozen = append(frozen, d.Function.Name)
	}
	session.SetFrozenToolNames(frozen)
	return stats
}

// sortByPersonaOrder restores the persona's own (group rank, name) order on defs.
//
// A def the persona does not name (the mandatory floor, a cohesion addition, an
// operator pin) sorts after every persona tool, by name. Both halves are a pure
// function of the tool NAMES present, so the same set always renders the same bytes.
func sortByPersonaOrder(defs, persona []llm.ToolDef) []llm.ToolDef {
	rank := make(map[string]int, len(persona))
	for i, d := range persona {
		rank[strings.ToLower(strings.TrimSpace(d.Function.Name))] = i
	}
	rankOf := func(d llm.ToolDef) int {
		if r, ok := rank[strings.ToLower(strings.TrimSpace(d.Function.Name))]; ok {
			return r
		}
		return len(persona)
	}
	sort.SliceStable(defs, func(i, j int) bool {
		ri, rj := rankOf(defs[i]), rankOf(defs[j])
		if ri != rj {
			return ri < rj
		}
		return defs[i].Function.Name < defs[j].Function.Name
	})
	return defs
}

// AlwaysIncluder is the optional interface a ToolPruner may implement to
// declare which tool names are operator-pinned for a given session. The
// pin set survives both `filterToolDefsForPolicy` (operation-class admit
// list) and `MaxTools` truncation: a pinned name that the upstream pruner
// returned must always reach the turn surface, regardless of policy
// admission or truncation order.
//
// An authority-mutating pin stays confined on an artifact-write surface.
// Confinement is decided by the tool's own operation class, not by the turn
// policy, so a pinned name that mutates the authority layer is honored in the
// loop's `OperationAuthorityWrite` filter rather than at admission time.
type AlwaysIncluder interface {
	AlwaysIncluded(session *Session) []string
}
