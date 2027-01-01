package tools

import (
	"context"
	"strings"

	"roboticus/internal/llm"
)

// ToolCatalogRankLimit is how many ranked catalog entries get_tool_list returns
// for a query, and the pool request_tools draws its "Did you mean" names from.
const ToolCatalogRankLimit = 10

// semanticToolResolveFloor is the minimum cosine similarity required to
// auto-hydrate an unknown request_tools guess onto the turn surface (KOP-199).
// High enough that unrelated garbage guesses stay in unknown rather than
// hydrating a random tool.
const semanticToolResolveFloor = 0.55

// ResolveSemanticToolName resolves an unknown tool guess (such as a capability
// description like "web-interaction-method") against the registry's embedded
// tool descriptors and returns the best match when its cosine similarity clears
// semanticToolResolveFloor (KOP-199). Abstains when no real embedder is active.
func ResolveSemanticToolName(ctx context.Context, reg *Registry, ec *llm.EmbeddingClient, query string) (string, float64, bool) {
	query = strings.TrimSpace(query)
	if reg == nil || query == "" || ec == nil || ec.Mode() == llm.EmbedModeFallback {
		return "", 0, false
	}
	descriptors := reg.Descriptors()
	if !anyDescriptorEmbedded(descriptors) {
		return "", 0, false
	}
	queryEmbedding, _ := embedQuery(ctx, ec, query)
	if len(queryEmbedding) == 0 || ec.Mode() == llm.EmbedModeFallback {
		return "", 0, false
	}
	ranked := RankTools(descriptors, queryEmbedding, ToolSearchConfig{})
	if len(ranked) == 0 || ranked[0].RawScore < semanticToolResolveFloor {
		return "", 0, false
	}
	return ranked[0].Descriptor.Name, ranked[0].RawScore, true
}

// RankCatalog ranks the registry's tools against query by embedding meaning and
// returns the top limit entries with ranked=true. The words in a tool's name
// never decide whether it is shown: on loyd (2026-11-18) a substring filter for
// "slack message" hid slack_post_message, and the model told the user that no
// messaging tool existed.
//
// When the embedder cannot rank semantically (empty query, no client, n-gram
// fallback, embed failure, or no embedded descriptors), RankCatalog abstains
// and returns the full catalog with ranked=false. The safe default is to show
// every tool, never a partial list built from words.
func RankCatalog(ctx context.Context, reg *Registry, ec *llm.EmbeddingClient, query string, limit int) ([]ToolCatalogEntry, bool) {
	descriptors := reg.Descriptors()
	query = strings.TrimSpace(query)
	entries, ranked, reason := rankCatalog(ctx, descriptors, ec, query, limit)
	// Rule 13: record which path served the catalog, so a later "tool not
	// found" answer is traceable to the ranking or to an abstain.
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name
		}
		status := "ranked"
		if !ranked {
			status = "abstain"
		}
		obs.RecordEvent("tool_catalog_ranked", status,
			"tool catalog served for a discovery query",
			"get_tool_list or request_tools listed catalog tools for the model.",
			map[string]any{"query": query, "ranked": ranked, "reason": reason, "returned": names, "catalog_size": len(descriptors)})
	}
	return entries, ranked
}

func rankCatalog(ctx context.Context, descriptors []*ToolDescriptor, ec *llm.EmbeddingClient, query string, limit int) ([]ToolCatalogEntry, bool, string) {
	full := func(reason string) ([]ToolCatalogEntry, bool, string) {
		out := make([]ToolCatalogEntry, len(descriptors))
		for i, d := range descriptors {
			out[i] = ToolCatalogEntry{Name: d.Name, Description: d.Description}
		}
		return out, false, reason
	}
	switch {
	case query == "":
		return full("empty_query")
	case ec == nil:
		return full("no_embedder")
	case ec.Mode() == llm.EmbedModeFallback:
		return full("ngram_fallback")
	case !anyDescriptorEmbedded(descriptors):
		return full("no_descriptor_embeddings")
	}
	queryEmbedding, _ := embedQuery(ctx, ec, query) // a failure is logged and reported as query_embed_failed below
	// The embed call itself can degrade to n-gram at runtime; those vectors do
	// not share the descriptors' space, so a ranking from them is noise.
	if len(queryEmbedding) == 0 || ec.Mode() == llm.EmbedModeFallback {
		return full("query_embed_failed")
	}
	ranked := RankTools(descriptors, queryEmbedding, ToolSearchConfig{})
	if limit <= 0 || limit > len(ranked) {
		limit = len(ranked)
	}
	out := make([]ToolCatalogEntry, limit)
	for i := range out {
		out[i] = ToolCatalogEntry{Name: ranked[i].Descriptor.Name, Description: ranked[i].Descriptor.Description}
	}
	return out, true, "ok"
}

func anyDescriptorEmbedded(descriptors []*ToolDescriptor) bool {
	for _, d := range descriptors {
		if len(d.Embedding) > 0 {
			return true
		}
	}
	return false
}
