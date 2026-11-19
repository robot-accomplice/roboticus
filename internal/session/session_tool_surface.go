package session

import (
	"kopos/internal/llm"
	"strings"
)

// SetToolCatalog stores the rendered tool catalog for prompt injection.
// Called by the pipeline's PruneTools path (or the adapter fallback) after
// SelectToolDefsWithCatalog produces the catalog band; consumed by
// buildAgentContext to feed ContextBuilder.SetToolCatalog.
func (s *Session) SetToolCatalog(c string) { s.toolCatalog = c }

// ToolCatalog returns the pipeline-computed tool catalog, if any.
func (s *Session) ToolCatalog() string { return s.toolCatalog }

// SetCatalogToolNames records the catalog-band tool names (the on-demand surface
// loadable via request_tools) structurally. Set by the pruning stage alongside
// SetToolCatalog. Stores a copy so later mutations don't leak through a shared
// backing array.
func (s *Session) SetCatalogToolNames(names []string) {
	s.catalogToolNames = append([]string(nil), names...)
}

// CatalogToolNames returns the catalog-band tool names for the current turn.
func (s *Session) CatalogToolNames() []string { return s.catalogToolNames }

// NoteOffSurfaceRealToolBlocked records that the model deliberately called a REAL
// registered tool that the selected surface had pruned (blocked
// tool_not_selected). Deduplicates so repeated calls of the same tool record one
// entry. The agent loop is the only writer; the pipeline reads it to decide
// whether to widen the envelope and retry. Unknown/spurious tool names must NOT
// be passed here: they keep the plain block.
func (s *Session) NoteOffSurfaceRealToolBlocked(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	for _, existing := range s.offSurfaceRealToolBlocked {
		if strings.EqualFold(existing, name) {
			return
		}
	}
	s.offSurfaceRealToolBlocked = append(s.offSurfaceRealToolBlocked, name)
}

// OffSurfaceRealToolBlockedTools returns the real registered tool names blocked
// tool_not_selected this turn. Empty when none were blocked.
func (s *Session) OffSurfaceRealToolBlockedTools() []string {
	return s.offSurfaceRealToolBlocked
}

// ConsumeOffSurfaceRealToolBlocked returns whether any real registered tool was
// blocked off-surface this turn and clears the signal, so a single
// envelope-widening retry is driven per blocked-surface pass rather than looping.
func (s *Session) ConsumeOffSurfaceRealToolBlocked() bool {
	blocked := len(s.offSurfaceRealToolBlocked) > 0
	s.offSurfaceRealToolBlocked = nil
	return blocked
}

// Per-turn pipeline context accessors (execution note, task verification hints,
// required action evidence, perception, agent role, turn envelope/classification,
// source/expected artifacts, prior failed sources, inspection/destination targets)
// moved to session_turn_context.go.

// SetSelectedToolDefs records the tool set the pipeline selected for this
// turn (after query-time semantic ranking + token-budget enforcement).
// Callers should always pass a newly-allocated slice so later mutations
// don't leak through shared backing arrays; this setter stores the
// reference as-is and does not copy.
func (s *Session) SetSelectedToolDefs(defs []llm.ToolDef) { s.selectedToolDefs = defs }

// SelectedToolDefs returns the pipeline-selected tool set for this turn,
// or nil if no pruning stage ran. Returns the underlying slice by
// reference: callers must not mutate. Consumers that need to append
// should copy first.
func (s *Session) SelectedToolDefs() []llm.ToolDef { return s.selectedToolDefs }

// SetReadOnlyToolSurface confines this turn to read-only tools (set for
// read-only agency action classes). See readOnlyToolSurface.
func (s *Session) SetReadOnlyToolSurface(v bool) { s.readOnlyToolSurface = v }

// ReadOnlyToolSurface reports whether this turn is confined to read-only tools.
func (s *Session) ReadOnlyToolSurface() bool { return s.readOnlyToolSurface }
