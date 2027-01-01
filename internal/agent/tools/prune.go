// prune.go is the orchestration entry point for query-time tool
// selection. Callers (daemon context builder, HTTP route handlers)
// pass their Registry + embedding client + current user query and
// get back the pruned []llm.ToolDef ready to attach to an LLM
// request.
//
// The three pieces fit together as:
//
//   Registry.Descriptors()   → candidate set (with cached embeddings)
//   EmbeddingClient.EmbedSingle(query) → query vector
//   SearchAndPrune(candidates, query, config) → selected set
//   toToolDefs(selected)     → the injected list
//
// Any failure in embedding gracefully degrades to "descriptors
// without embeddings score 0 and AlwaysInclude still pins the
// essentials" — see the EmbeddingStatus field in ToolSearchStats.

package tools

import (
	"context"
	"encoding/json"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
)

// SelectToolDefsWithCatalog is SelectToolDefs plus the catalog band: native
// defs are full-schema, query-ranked and directly callable; the catalog is the
// WHOLE registry as thin name+description rows for request_tools hydration,
// rendered in a fixed order so it is byte-stable turn to turn (StableToolCatalog).
func SelectToolDefsWithCatalog(ctx context.Context, registry *Registry, ec *llm.EmbeddingClient, query string, config ToolSearchConfig) ([]llm.ToolDef, []ToolCatalogEntry, ToolSearchStats) {
	if registry == nil {
		return nil, nil, ToolSearchStats{}
	}
	descriptors := registry.Descriptors()
	if len(descriptors) == 0 {
		return nil, nil, ToolSearchStats{}
	}
	queryEmbedding, embedErr := embedQuery(ctx, ec, query)
	// The native set is query-ranked; the catalog is NOT. StableToolCatalog renders the
	// whole registry in (Source, Name) order so the block is byte-identical across turns and
	// llama.cpp can keep its KV prefix. Ranking it per query was the defect.
	native, stats := SearchAndPrune(descriptors, queryEmbedding, config)
	catalog := StableToolCatalog(descriptors, config.CatalogScope)
	// KOP-419 RCA: record whether a persona scope narrowed the band and to how many rows,
	// so a trace shows why a tool was absent from the catalog.
	stats.CatalogScoped = config.CatalogScope != nil
	stats.CatalogSize = len(catalog)
	stats.Query = query
	if embedErr != nil {
		stats.QueryEmbedError = embedErr.Error()
	}
	return defsFromRanked(registry, native), catalog, stats
}

// embedQuery embeds query via ec when both are non-nil and query is
// non-empty. A failed embed leaves ranking to always_include only, so it is
// logged at Warn and returned for the trace.
func embedQuery(ctx context.Context, ec *llm.EmbeddingClient, query string) ([]float32, error) {
	if query == "" || ec == nil {
		return nil, nil
	}
	emb, err := ec.EmbedSingle(ctx, query, llm.TaskSearchQuery)
	if err != nil {
		log.Warn().Err(err).Msg("tool_search: query embed failed; tool ranking falls back to always_include only")
		return nil, err
	}
	return emb, nil
}

// defsFromRanked builds the []llm.ToolDef slice from ranked tools,
// fetching each tool's full parameter schema from the registry.
func defsFromRanked(registry *Registry, ranked []RankedTool) []llm.ToolDef {
	defs := make([]llm.ToolDef, 0, len(ranked))
	for _, r := range ranked {
		defs = append(defs, llm.ToolDef{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        r.Descriptor.Name,
				Description: r.Descriptor.Description,
				Parameters:  lookupSchema(registry, r.Descriptor.Name),
			},
		})
	}
	return defs
}

// lookupSchema fetches the JSON parameter schema for a named tool
// from the registry. Kept separate from ToolDescriptor so the
// descriptor (rank-relevant fields only) stays lightweight.
// Returns nil for unknown tools — a defensive case the ranker
// shouldn't produce but the type system doesn't prevent.
func lookupSchema(registry *Registry, name string) json.RawMessage {
	tool := registry.Get(name)
	if tool == nil {
		return nil
	}
	return wireSchema(tool.ParameterSchema())
}
