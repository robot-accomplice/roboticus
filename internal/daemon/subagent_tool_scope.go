package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

// scopeToolSurfaceForSubagent trims the tool surface offered to the model to the running
// subagent's allow-list (KOP-325, layer 1: EXPOSURE). It returns the defs to use and re-wires
// them onto ctxBuilder. An agent with no allow-list (or no sub_agents row) is returned unchanged.
//
// WHY here and not in applyPromptProfileForSession: that resolves the agent's identity, but only
// AFTER the surface is chosen and wired onto the builder, so it is too late to trim the offered
// defs. This runs between selectContextTools and buildContextSystemPrompt, so the prompt-layer
// tool roster is derived from the trimmed set and never names a tool the subagent may not call.
//
// This is exposure only. Dispatch enforcement (Loop.blockToolNotAllowedForSubagent) is the
// boundary; a model can name a tool it was never shown. The rendered catalog TEXT (the hydratable
// band listing) is not re-rendered here, so it can still mention a disallowed tool by name;
// calling it is refused at dispatch. A failed lookup leaves the surface untouched on purpose:
// the dispatch guard fails closed on the same error, so no call can slip through.
func scopeToolSurfaceForSubagent(ctx context.Context, store *db.Store, sess *session.Session, ctxBuilder *agent.ContextBuilder, defs []llm.ToolDef) []llm.ToolDef {
	if store == nil || sess == nil || sess.AgentID == "" {
		return defs
	}
	spec, err := db.NewSubagentCompositionRepository(store).GetByName(ctx, sess.AgentID)
	if err != nil {
		log.Warn().Err(err).Str("agent", sess.AgentID).Msg("subagent tool scope lookup failed; dispatch guard will fail closed")
		return defs
	}
	if spec == nil || spec.AllowedTools == nil {
		return defs
	}
	allowed := make(map[string]struct{}, len(spec.AllowedTools))
	for _, n := range spec.AllowedTools {
		allowed[n] = struct{}{}
	}
	scoped := make([]llm.ToolDef, 0, len(defs))
	for _, d := range defs {
		if _, ok := allowed[d.Function.Name]; ok {
			scoped = append(scoped, d)
		}
	}
	var catalog []string
	for _, n := range sess.CatalogToolNames() {
		if _, ok := allowed[n]; ok {
			catalog = append(catalog, n)
		}
	}
	sess.SetCatalogToolNames(catalog)
	// The session's selected set is trimmed too so the dispatch-time surface guard agrees with
	// what the model was shown.
	sess.SetSelectedToolDefs(scoped)
	ctxBuilder.SetTools(scoped)
	// Drop the FROZEN persona set (KOP-419). A subagent surface is narrowed mid-turn,
	// so it is a different rendered prefix from the persona's whatever happens here and
	// has no frozen prefix to protect. Inheriting the parent's set would be worse than
	// useless: the scoped surface is a SUBSET of the persona's, so every tool on it
	// would be protected and the budget evictor would be disabled for this turn.
	sess.SetFrozenToolNames(nil)
	ctxBuilder.SetFrozenToolNames(nil)
	return scoped
}
