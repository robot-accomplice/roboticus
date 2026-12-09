// Hybrid search over memory_fts.
//
// Production never attached a vector index, so this search has always been FTS-only: the BM25
// score, normalized to (0, 1], scaled by (1 - hybrid_weight). Tier scoring and thresholds were
// tuned against that scaled value, so the scaling stays. Semantic ranking happens later, in the
// reranker, against the query embedding.

package db

import (
	"context"
	"sort"
	"strings"
)

// VectorSearchResult is one memory search hit with its blended score.
type VectorSearchResult struct {
	SourceTable    string  `json:"source_table"`
	SourceID       string  `json:"source_id"`
	ContentPreview string  `json:"content_preview"`
	Similarity     float64 `json:"similarity"`
	FTSScore       float64 `json:"fts_score,omitempty"` // normalized BM25 score before weighting
}

// HybridSearch runs BM25 text search over memory_fts. Similarity is the normalized BM25 score
// times (1 - hybridWeight). A weight of 1.0 or more returns nothing.
func HybridSearch(ctx context.Context, store *Store, queryText string, limit int, hybridWeight float64) []VectorSearchResult {
	return HybridSearchScoped(ctx, store, queryText, limit, hybridWeight, nil)
}

// HybridSearchScoped is HybridSearch restricted to rows that carry EVERY scope in filters. The
// filter is inside the SQL, before the limit, so out-of-scope rows cannot crowd in-scope rows out
// of the top N. With no filters it is exactly HybridSearch.
func HybridSearchScoped(
	ctx context.Context,
	store *Store,
	queryText string,
	limit int,
	hybridWeight float64,
	filters []Scope,
) []VectorSearchResult {
	return HybridSearchFTS(ctx, store, SanitizeFTSQuery(queryText), limit, hybridWeight, filters)
}

// HybridSearchFTS is HybridSearchScoped with an FTS5 query the caller built, so a search candidate
// of the memory search bake-off can choose how the question becomes a query.
func HybridSearchFTS(
	ctx context.Context,
	store *Store,
	ftsQuery string,
	limit int,
	hybridWeight float64,
	filters []Scope,
) []VectorSearchResult {
	if limit <= 0 {
		return nil
	}
	if ftsQuery == "" || hybridWeight >= 1.0 {
		return nil
	}

	scopeSQL, scopeArgs := ScopeFilterClauseCol("memory_fts.source_table", "memory_fts.source_id", filters)
	rows, err := store.QueryContext(ctx,
		`SELECT content, source_table, source_id, bm25(memory_fts) AS score
		 FROM memory_fts
		 WHERE memory_fts MATCH ?`+scopeSQL+`
		 ORDER BY score
		 LIMIT ?`,
		append(append([]any{ftsQuery}, scopeArgs...), limit*2)...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	// Deduplicate by (source_table, source_id); the first (best) row wins.
	seen := make(map[string]struct{})
	var results []VectorSearchResult
	for rows.Next() {
		var content, sourceTable, sourceID string
		var bm25Score float64
		if rows.Scan(&content, &sourceTable, &sourceID, &bm25Score) != nil {
			continue
		}
		k := sourceTable + "|" + sourceID
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}

		// BM25 returns negative values (more negative = better match).
		// Normalize to (0, 1]: score = 1 / (1 - bm25).
		// bm25=-10 → 0.09, bm25=-1 → 0.5, bm25=0 → 1.0.
		// Guard: bm25 >= 1.0 would cause div-by-zero (unreachable in
		// SQLite's BM25 impl, but defensive).
		var ftsScore float64
		if bm25Score >= 1.0 {
			ftsScore = 1.0
		} else {
			ftsScore = 1.0 / (1.0 - bm25Score)
		}
		preview := content
		if len(preview) > 200 {
			preview = preview[:200]
		}
		results = append(results, VectorSearchResult{
			SourceTable:    sourceTable,
			SourceID:       sourceID,
			ContentPreview: preview,
			Similarity:     ftsScore * (1.0 - hybridWeight),
			FTSScore:       ftsScore,
		})
	}

	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Similarity > results[j].Similarity
	})
	if len(results) > limit {
		results = results[:limit]
	}
	return results
}

// SanitizeFTSQuery escapes FTS5 special characters to prevent syntax errors.
func SanitizeFTSQuery(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	// Remove FTS5 operators that could cause parse errors.
	replacer := strings.NewReplacer(
		"*", "", "\"", "", "(", "", ")", "",
		"AND", "", "OR", "", "NOT", "", "NEAR", "",
	)
	cleaned := replacer.Replace(query)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return ""
	}
	// Quote each word for exact match.
	words := strings.Fields(cleaned)
	return "\"" + strings.Join(words, "\" \"") + "\""
}
