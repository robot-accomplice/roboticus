package memory

import (
	"context"
	"fmt"
	"sort"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/db/vecstore"
)

// The search legs of the bake-off candidates. Every tier finds its candidate rows through
// ftsQuery and hybridSearch, so a candidate changes all tiers at once, and the fuser, reranker
// and age handling after them stay shared.

// rrfTerm is the reciprocal rank fusion score of rank r (1-based) for rank constant k (Cormack et
// al., 2009; memory.rrf_k), scaled so rank 1 scores 1. A larger k makes the first ranks of a leg
// differ less than in a plain 1/r.
func rrfTerm(k float64, rank int) float64 { return (k + 1) / (k + float64(rank)) }

// usesKeywordAny reports whether the candidate's keyword legs use the any-term query (C2, C4).
func (mr *Retriever) usesKeywordAny() bool {
	c := mr.config.Search.effective()
	return c == SearchKeywordAny || c == SearchHybridRRF || c == SearchQueryExpansion
}

// ftsQuery turns the question into the FTS5 query of this retriever's candidate. C3 has no keyword
// leg, so its query is empty and the keyword legs do not run.
func (mr *Retriever) ftsQuery(ctx context.Context, query string) string {
	switch {
	case mr.config.Search.effective() == SearchVectorExact:
		return ""
	case mr.usesKeywordAny():
		return db.AnyTermFTSQuery(expandedQueryText(ctx, query))
	default:
		return db.SanitizeFTSQuery(query)
	}
}

// ftsRankOrder is the ORDER BY of the keyword legs that had none. C1 keeps their unordered LIMIT,
// so its runs stay the baseline; an any-term match without a ranking returns an arbitrary 20 of
// many rows, so C2 and C4 rank by bm25.
func (mr *Retriever) ftsRankOrder() string {
	if mr.usesKeywordAny() {
		return `
				 ORDER BY bm25(memory_fts)`
	}
	return ""
}

// vectorLegStates are the episodic states the first episodic leg may load. A vector leg compares
// promoted episodes too (the keyword legs reach them through their own promoted leg).
func (mr *Retriever) vectorLegStates() []string {
	switch mr.config.Search.effective() {
	case SearchVectorExact, SearchHybridRRF:
		return []string{"active", "promoted"}
	default:
		return []string{"active"}
	}
}

// hybridSearch finds candidate rows across tiers for this retriever's candidate. Similarity keeps
// the scale the tiers expect: the best row of a leg scores (1 - weight) for the keyword leg and
// weight for the vector leg, as HybridWeight defines (0 = keyword only, 1 = vector only).
//
// pool is the rows the caller reads (db.SearchPool): each leg ranks only those rows before its
// limit.
func (mr *Retriever) hybridSearch(ctx context.Context, query string, pool db.SearchPool, limit int, weight float64) []db.VectorSearchResult {
	switch mr.config.Search.effective() {
	case SearchVectorExact:
		return mr.vectorSearch(ctx, pool, limit, weight)
	case SearchHybridRRF:
		return mergeByRRF(mr.keywordSearch(ctx, query, pool, limit, weight), mr.vectorSearch(ctx, pool, limit, weight), weight, mr.config.Settings.RRFK)
	default:
		return mr.keywordSearch(ctx, query, pool, limit, weight)
	}
}

func (mr *Retriever) keywordSearch(ctx context.Context, query string, pool db.SearchPool, limit int, weight float64) []db.VectorSearchResult {
	return db.HybridSearchFTS(ctx, mr.store, mr.ftsQuery(ctx, query), limit, weight, ScopeFiltersFrom(ctx), pool)
}

// vectorSearch is the C3 leg. Without a query vector (no embedder, or the embedding failed) it
// finds nothing; the recall evaluation records that case as embed_failed.
func (mr *Retriever) vectorSearch(ctx context.Context, pool db.SearchPool, limit int, weight float64) []db.VectorSearchResult {
	qv := queryEmbeddingFromContext(ctx)
	if len(qv) == 0 || mr.embedClient == nil || weight <= 0 {
		return nil
	}
	results := mr.nearestVectors(ctx, qv, mr.embedClient.CurrentEmbeddingVersion(), pool, limit)
	if len(results) == 0 || results[0].Cosine <= 0 {
		return nil
	}
	best := results[0].Cosine
	for i := range results {
		results[i].Similarity = weight * max(results[i].Cosine, 0) / best
	}
	return results
}

// VectorBackendKey is the trace annotation of the last vector search of a turn: a VectorBackend.
const VectorBackendKey = "retrieval.vector_backend"

// VectorBackend says which store answered a vector search (index or row_store), what the index
// did, and why it fell back to the row store.
type VectorBackend struct {
	Backend    string          `json:"backend"`
	Index      *vecstore.Stats `json:"index,omitempty"`
	IndexError string          `json:"index_error,omitempty"`
}

// nearestVectors is the vector leg's top limit rows. The index answers when it is attached; when
// it fails, the row store answers with the same rows, slower, and the trace records why.
func (mr *Retriever) nearestVectors(ctx context.Context, qv []float32, version string, pool db.SearchPool, limit int) []db.VectorSearchResult {
	filters := ScopeFiltersFrom(ctx)
	return memoNearest(ctx, fmt.Sprint(version, filters, pool), limit, func(limit int) []db.VectorSearchResult {
		return mr.searchVectors(ctx, qv, version, pool, limit, filters)
	})
}

func (mr *Retriever) searchVectors(ctx context.Context, qv []float32, version string, pool db.SearchPool, limit int, filters []db.Scope) []db.VectorSearchResult {
	tracer := retrievalTracerFromContext(ctx)
	if mr.vectorIndex != nil {
		results, st, err := mr.vectorIndex.Search(ctx, qv, version, limit, filters, pool)
		if err == nil {
			if tracer != nil {
				tracer.Annotate(VectorBackendKey, VectorBackend{Backend: "index", Index: &st})
			}
			return results
		}
		log.Warn().Err(err).Msg("vector index search failed; reading the row store")
		if tracer != nil {
			tracer.Annotate(VectorBackendKey, VectorBackend{Backend: "row_store", IndexError: err.Error()})
		}
		return db.VectorSearch(ctx, mr.store, qv, version, limit, filters, pool)
	}
	if tracer != nil {
		tracer.Annotate(VectorBackendKey, VectorBackend{Backend: "row_store"})
	}
	return db.VectorSearch(ctx, mr.store, qv, version, limit, filters, pool)
}

// mergeByRRF merges the keyword and vector results by weighted reciprocal rank fusion. A row's
// score is (1-w)(k+1)/(k+r_keyword) + w(k+1)/(k+r_vector), each term only for the legs that found
// it, so the first row of both legs scores 1 and the first row of one leg scores that leg's weight.
//
// It returns every row of both legs, which the leg limits already bound. A cut after the merge kept
// only vector rows: at weight 0.7 a keyword-only row scores at most 0.30 and the 20th vector row
// 0.53, so the keyword leg could only re-order what the vector leg found (2026-12-09 breakdown).
// The tier budget decides what is rendered.
func mergeByRRF(keyword, vector []db.VectorSearchResult, weight, k float64) []db.VectorSearchResult {
	merged := map[string]*db.VectorSearchResult{}
	var order []string
	add := func(results []db.VectorSearchResult, legWeight float64, isVector bool) {
		for rank, r := range results {
			key := r.SourceTable + "|" + r.SourceID
			m, ok := merged[key]
			if !ok {
				cp := r
				cp.Similarity, cp.FTSScore, cp.BM25, cp.Cosine = 0, 0, 0, 0
				m = &cp
				merged[key] = m
				order = append(order, key)
			}
			m.Similarity += legWeight * rrfTerm(k, rank+1)
			if isVector {
				m.Cosine = r.Cosine
			} else {
				m.FTSScore, m.BM25 = r.FTSScore, r.BM25
			}
		}
	}
	add(keyword, 1-weight, false)
	add(vector, weight, true)
	out := make([]db.VectorSearchResult, 0, len(order))
	for _, k := range order {
		out = append(out, *merged[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Similarity > out[j].Similarity })
	return out
}

// keywordStrengthOf is the keyword strength of a search result, 0 when no keyword leg found it.
func keywordStrengthOf(r db.VectorSearchResult) float64 {
	if r.FTSScore <= 0 {
		return 0
	}
	return db.KeywordStrength(r.BM25)
}

// episodicRelevance gives each episodic candidate its relevance in [0, 1] for this retriever's
// candidate: keyword strength relative to the best (C1, C2), cosine relative to the best (C3), or
// weighted reciprocal rank fusion of both ranks, relative to the best (C4).
func (mr *Retriever) episodicRelevance(cands []episodicCandidate, weight float64) []float64 {
	rel := make([]float64, len(cands))
	byLeg := func(value func(episodicCandidate) float64) []float64 {
		best := 0.0
		for _, c := range cands {
			best = max(best, value(c))
		}
		out := make([]float64, len(cands))
		if best > 0 {
			for i, c := range cands {
				out[i] = max(value(c), 0) / best
			}
		}
		return out
	}
	fts := func(c episodicCandidate) float64 { return c.fts }
	vec := func(c episodicCandidate) float64 { return c.vec }
	switch mr.config.Search.effective() {
	case SearchVectorExact:
		return byLeg(vec)
	case SearchHybridRRF:
		kwRank, vecRank := ranksBy(cands, fts), ranksBy(cands, vec)
		best := 0.0
		for i := range cands {
			if kwRank[i] > 0 {
				rel[i] += (1 - weight) * rrfTerm(mr.config.Settings.RRFK, kwRank[i])
			}
			if vecRank[i] > 0 {
				rel[i] += weight * rrfTerm(mr.config.Settings.RRFK, vecRank[i])
			}
			best = max(best, rel[i])
		}
		if best > 0 {
			for i := range rel {
				rel[i] /= best
			}
		}
		return rel
	default:
		return byLeg(fts)
	}
}

// relevanceHasVector reports whether episodicRelevance already holds the vector leg (C3, C4).
func (mr *Retriever) relevanceHasVector() bool {
	switch mr.config.Search.effective() {
	case SearchVectorExact, SearchHybridRRF:
		return true
	}
	return false
}

// ranksBy returns the 1-based rank of each candidate by value, highest first; 0 when its value is 0.
func ranksBy(cands []episodicCandidate, value func(episodicCandidate) float64) []int {
	idx := make([]int, 0, len(cands))
	for i, c := range cands {
		if value(c) > 0 {
			idx = append(idx, i)
		}
	}
	sort.SliceStable(idx, func(a, b int) bool { return value(cands[idx[a]]) > value(cands[idx[b]]) })
	ranks := make([]int, len(cands))
	for r, i := range idx {
		ranks[i] = r + 1
	}
	return ranks
}

// withLimit returns args with the row limit appended, for a query that ends in LIMIT ?. It copies
// args so a shared scope argument slice is never written.
func withLimit(args []any, limit int) []any {
	return append(append(make([]any, 0, len(args)+1), args...), limit)
}

// mergePoolsByScore is the union of the results of several search pools, best Similarity first.
// Each pool is ranked on its own scale, best row near 1, so no pool comes first by its order.
func mergePoolsByScore(pools ...[]db.VectorSearchResult) []db.VectorSearchResult {
	var out []db.VectorSearchResult
	for _, p := range pools {
		out = append(out, p...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Similarity > out[j].Similarity })
	return out
}

// scaleSimilarity multiplies the Similarity of every result by w.
func scaleSimilarity(results []db.VectorSearchResult, w float64) []db.VectorSearchResult {
	for i := range results {
		results[i].Similarity *= w
	}
	return results
}

// searchTier searches every pool of a memory table (db.PoolsOf) and merges them by score, a row of
// outside text at memory.outside_rank_weight. Every tier reads its candidates through it, so no
// class of rows can take every place of another (2026-12-16 store copy).
func (mr *Retriever) searchTier(ctx context.Context, query, layer string, limit int, weight float64) []db.VectorSearchResult {
	var pools [][]db.VectorSearchResult
	for _, pool := range db.PoolsOf(layer) {
		r := mr.hybridSearch(ctx, query, pool, limit, weight)
		if pool.Source == db.PoolOutside {
			r = scaleSimilarity(r, mr.config.Settings.OutsideRankWeight)
		}
		pools = append(pools, r)
	}
	return mergePoolsByScore(pools...)
}
