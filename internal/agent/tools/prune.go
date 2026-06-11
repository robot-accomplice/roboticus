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

// SelectToolDefs runs the query-time ranking pipeline and returns
// the selected []llm.ToolDef plus telemetry stats. Intended caller:
// daemon context-builder wiring (daemon_adapters.go), which
// previously injected every tool via Registry.ToolDefs().
//
// Zero-arg semantics:
//   - If registry is nil or has no tools, returns an empty slice +
//     zero stats.
//   - If query is empty (no user message yet — e.g., a turn-zero
//     warm-up with nothing but system context), skip embedding and
//     select AlwaysInclude only. This is the cheapest possible
//     tool payload while still giving the model memory + delegation
//     reach.
//   - If ec is nil or fails, proceed with zero-scored descriptors.
//     AlwaysInclude still works; non-essential tools score equally
//     and fall out by token budget.
func SelectToolDefs(ctx context.Context, registry *Registry, ec *llm.EmbeddingClient, query string, config ToolSearchConfig) ([]llm.ToolDef, ToolSearchStats) {
	if registry == nil {
		return nil, ToolSearchStats{}
	}

	descriptors := registry.Descriptors()
	if len(descriptors) == 0 {
		return nil, ToolSearchStats{}
	}

	queryEmbedding := embedQuery(ctx, ec, query)
	selected, stats := SearchAndPrune(descriptors, queryEmbedding, config)
	return defsFromRanked(registry, selected), stats
}

// SelectToolDefsWithCatalog is SelectToolDefs plus the catalog band: native
// defs are full-schema and directly callable; the catalog is the embedder-ranked
// remainder as thin name+description rows for request_tools hydration.
func SelectToolDefsWithCatalog(ctx context.Context, registry *Registry, ec *llm.EmbeddingClient, query string, config ToolSearchConfig) ([]llm.ToolDef, []ToolCatalogEntry, ToolSearchStats) {
	if registry == nil {
		return nil, nil, ToolSearchStats{}
	}
	descriptors := registry.Descriptors()
	if len(descriptors) == 0 {
		return nil, nil, ToolSearchStats{}
	}
	queryEmbedding := embedQuery(ctx, ec, query)
	native, catalog := SearchAndPruneWithCatalog(descriptors, queryEmbedding, config)
	_, stats := SearchAndPrune(descriptors, queryEmbedding, config)
	return defsFromRanked(registry, native), catalog, stats
}

// embedQuery embeds query via ec when both are non-nil and query is
// non-empty. Mirrors the nil-safe + error-fallback logic previously
// inline in SelectToolDefs.
func embedQuery(ctx context.Context, ec *llm.EmbeddingClient, query string) []float32 {
	if query == "" || ec == nil {
		return nil
	}
	emb, err := ec.EmbedSingle(ctx, query, llm.TaskSearchQuery)
	if err != nil {
		log.Debug().Err(err).Msg("tool_search: query embed failed; tool ranking falls back to always_include only")
		return nil
	}
	return emb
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
	return tool.ParameterSchema()
}
