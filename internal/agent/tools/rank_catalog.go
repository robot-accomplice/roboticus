package tools

import (
	"context"
	"strings"

	"kopos/internal/llm"
)

// ToolCatalogRankLimit is how many ranked catalog entries get_tool_list returns
// for a query, and the pool request_tools draws its "Did you mean" names from.
const ToolCatalogRankLimit = 10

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
