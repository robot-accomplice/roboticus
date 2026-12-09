package db

import (
	"context"
	"sort"

	"kopos/internal/vecmath"
)

// WHY. Candidate C3 of the memory search bake-off (docs/decisions/2026-12-09-memory-search.md):
// find memory rows by meaning. It compares the query vector with every stored vector of the same
// embedding version (KOP-417: another version is another vector space) and keeps the top limit.
// No index: the corpus is hundreds of rows. Only rows retrieval may show are compared: active and
// promoted episodes, active semantic facts.

// VectorSearch returns the stored rows nearest to queryVec by cosine, best first, restricted to
// rows that carry every scope in filters. Similarity and Cosine hold the cosine; FTSScore is 0.
func VectorSearch(ctx context.Context, store *Store, queryVec []float32, version string, limit int, filters []Scope) []VectorSearchResult {
	if limit <= 0 || len(queryVec) == 0 || version == "" {
		return nil
	}
	scopeSQL, scopeArgs := ScopeFilterClauseCol("e.source_table", "e.source_id", filters)
	rows, err := store.QueryContext(ctx,
		`SELECT e.source_table, e.source_id, COALESCE(e.content_preview, ''), e.embedding_blob
		   FROM embeddings e
		  WHERE e.embedding_version = ? AND e.embedding_blob IS NOT NULL
		    AND ((e.source_table = 'episodic_memory' AND e.source_id IN
		           (SELECT id FROM episodic_memory WHERE memory_state IN ('active', 'promoted')))
		      OR (e.source_table = 'semantic_memory' AND e.source_id IN
		           (SELECT id FROM semantic_memory WHERE memory_state = 'active')))`+scopeSQL,
		append([]any{version}, scopeArgs...)...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	var results []VectorSearchResult
	for rows.Next() {
		var table, id, preview string
		var blob []byte
		if rows.Scan(&table, &id, &preview, &blob) != nil {
			continue
		}
		vec := BlobToEmbedding(blob)
		if len(vec) != len(queryVec) {
			continue
		}
		cos := vecmath.CosineSimilarity(queryVec, vec)
		results = append(results, VectorSearchResult{
			SourceTable: table, SourceID: id, ContentPreview: preview, Similarity: cos, Cosine: cos,
		})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Cosine > results[j].Cosine })
	if len(results) > limit {
		results = results[:limit]
	}
	return results
}
