// Hybrid search over memory_fts.
//
// Production never attached a vector index, so this search has always been FTS-only: the BM25
// score, normalized to (0, 1], scaled by (1 - hybrid_weight). Tier scoring and thresholds were
// tuned against that scaled value, so the scaling stays. Semantic ranking happens later, in the
// reranker, against the query embedding.

package db

import (
	"context"
	"kopos/internal/textutil"
	"sort"
	"strings"
)

// VectorSearchResult is one memory search hit with its blended score.
type VectorSearchResult struct {
	SourceTable    string  `json:"source_table"`
	SourceID       string  `json:"source_id"`
	ContentPreview string  `json:"content_preview"`
	Similarity     float64 `json:"similarity"`
	FTSScore       float64 `json:"fts_score,omitempty"` // bm25 relative to the best hit of the query, before weighting
	BM25           float64 `json:"bm25,omitempty"`      // raw FTS5 bm25: lower is a better match
	Cosine         float64 `json:"cosine,omitempty"`    // cosine to the query vector (vector leg); 0 if not compared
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
	return HybridSearchFTS(ctx, store, SanitizeFTSQuery(queryText), limit, hybridWeight, filters, SearchPool{})
}

// HybridSearchFTS is HybridSearchScoped with an FTS5 query the caller built, so a search candidate
// of the memory search bake-off can choose how the question becomes a query. It ranks only the rows
// of pool (SearchPool).
func HybridSearchFTS(
	ctx context.Context,
	store *Store,
	ftsQuery string,
	limit int,
	hybridWeight float64,
	filters []Scope,
	pool SearchPool,
) []VectorSearchResult {
	if limit <= 0 {
		return nil
	}
	if ftsQuery == "" || hybridWeight >= 1.0 {
		return nil
	}

	scopeSQL, scopeArgs := ScopeFilterClauseCol("memory_fts.source_table", "memory_fts.source_id", filters)
	layerSQL, layerArgs := PoolFilterClause("memory_fts.source_table", "memory_fts.source_id", pool)
	scopeSQL, scopeArgs = layerSQL+scopeSQL, append(layerArgs, scopeArgs...)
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
	best, haveBest := 0.0, false // rows come in bm25 order, so the first row is the best match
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

		if !haveBest {
			best, haveBest = bm25Score, true
		}
		ftsScore := RelativeBM25(bm25Score, best)
		preview := content
		if len(preview) > 200 {
			preview = textutil.TruncateBytes(preview, 200)
		}
		results = append(results, VectorSearchResult{
			SourceTable:    sourceTable,
			SourceID:       sourceID,
			ContentPreview: preview,
			Similarity:     ftsScore * (1.0 - hybridWeight),
			FTSScore:       ftsScore,
			BM25:           bm25Score,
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

// ftsScoreFloor keeps every keyword hit above zero: callers read FTSScore > 0 as "a keyword leg
// found this row".
const ftsScoreFloor = 1e-6

// KeywordStrength is the strength of a keyword match from its FTS5 bm25: -bm25, which is higher for
// a better match. bm25 has no fixed scale (it depends on the corpus; in a tiny corpus it is close
// to 0), so compare strengths only within one query.
func KeywordStrength(bm25 float64) float64 { return max(-bm25, ftsScoreFloor) }

// RelativeBM25 scores a hit against the best hit of the same query: 1.0 for the best, lower for
// weaker matches. WHY: the first normalization, 1/(1-bm25), gave the best match the lowest score,
// and the search then kept the top `limit` by that score, so it dropped the best matches whenever
// more rows matched than the limit (live store copy 2026-12-09: bm25 -3.66 scored 0.215, bm25
// -1.67 scored 0.374). The best hit keeps the score of about 1.0 that tier thresholds expect.
func RelativeBM25(bm25, best float64) float64 {
	return min(max(KeywordStrength(bm25)/KeywordStrength(best), ftsScoreFloor), 1)
}

// PoolSource picks the rows of a search pool by who wrote them.
type PoolSource int

const (
	// PoolAnySource keeps every row.
	PoolAnySource PoolSource = iota
	// PoolOwn keeps the rows that are not outside text: what the principal said or the agent saw.
	PoolOwn
	// PoolOutside keeps the rows that source extraction took from text an outside author wrote.
	PoolOutside
)

// SearchPool is the set of rows one search leg ranks before its limit: one memory table (Layer ""
// is every table) and, for a table that holds outside text, one source class.
//
// WHY (2026-12-16): one pool cut to N rows lets the largest class of rows take all N. A search over
// every table let 387 facts from mail push the principal's episodes out of the top 20; a search of
// semantic_memory let the same facts push out every fact the principal stated. Each class now gets
// its own N, and fusion ranks the union.
type SearchPool struct {
	Layer  string
	Source PoolSource
}

// outsideRowSQL is, per memory table that can hold outside text, the predicate over its own
// columns that is true for an outside row.
var outsideRowSQL = map[string]string{
	"semantic_memory": "provenance = 'outside'",
	"knowledge_facts": KnowledgeFactOutsideSQL("knowledge_facts") + " <> ''",
}

// PoolFilterClause is the SQL that keeps only the rows of pool, for a query whose source table
// and source id are layerCol and idCol: " AND ..." and its arguments, or nothing for every row.
// The filter is inside the SQL, before the limit. For a query that reads pool.Layer itself, pass
// layerCol "" and idCol "": the clause then tests the table's own columns.
func PoolFilterClause(layerCol, idCol string, pool SearchPool) (string, []any) {
	if pool.Layer == "" {
		return "", nil
	}
	var sql string
	var args []any
	if layerCol != "" {
		sql, args = " AND "+layerCol+" = ?", []any{pool.Layer}
	}
	pred, ok := outsideRowSQL[pool.Layer]
	if !ok || pool.Source == PoolAnySource {
		return sql, args
	}
	not := ""
	if pool.Source == PoolOwn {
		not = "NOT "
	}
	if idCol == "" {
		return sql + " AND " + not + "(" + pred + ")", args
	}
	return sql + " AND " + idCol + " " + not + "IN (SELECT id FROM " + pool.Layer + " WHERE " + pred + ")", args
}
