package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"kopos/internal/db"
)

// WHY. The memory search bake-off (docs/decisions/2026-12-09-memory-search.md) measures each
// search candidate through the same retrieval a turn uses, on the same store copy and the same
// cases. A candidate is selected by name in RetrievalConfig.Search, so every candidate runs behind
// one setting and shares the fuser, the reranker and the age handling. The setting is experimental:
// it is set only by `kopos memory recall-eval --leg`, never by the daemon configuration, until the
// bake-off decides.

// SearchCandidate names the search mechanism retrieval uses to find candidate rows.
type SearchCandidate string

// SearchCurrent is candidate C1: FTS5 with every word of the question required, the recency leg,
// and the cosine reorder of episodic candidates. It is the default.
const SearchCurrent SearchCandidate = "current"

// SearchKeywordAny is candidate C2: function words dropped, any content term matches as a prefix,
// rows ranked by bm25 (db.AnyTermFTSQuery).
const SearchKeywordAny SearchCandidate = "keyword-any"

// searchCandidates maps each built candidate to its ID in the decision record. A candidate is
// added here when its leg is built, so --leg cannot select one that does not exist.
var searchCandidates = map[SearchCandidate]string{
	SearchCurrent:    "C1",
	SearchKeywordAny: "C2",
}

// ParseSearchCandidate returns the candidate with this name. An empty name is SearchCurrent.
func ParseSearchCandidate(name string) (SearchCandidate, error) {
	if name == "" {
		return SearchCurrent, nil
	}
	c := SearchCandidate(name)
	if _, ok := searchCandidates[c]; !ok {
		return "", fmt.Errorf("unknown search candidate %q (built: %s)", name, strings.Join(builtSearchCandidates(), ", "))
	}
	return c, nil
}

// effective returns the candidate, with the empty value read as SearchCurrent.
func (c SearchCandidate) effective() SearchCandidate {
	if c == "" {
		return SearchCurrent
	}
	return c
}

// RecordID is the candidate's ID in the decision record (C1 to C10).
func (c SearchCandidate) RecordID() string { return searchCandidates[c.effective()] }

func builtSearchCandidates() []string {
	names := make([]string, 0, len(searchCandidates))
	for c, id := range searchCandidates {
		names = append(names, fmt.Sprintf("%s (%s)", c, id))
	}
	sort.Strings(names)
	return names
}

// SearchCandidate is the candidate this retriever searches with. The recall evaluation records it
// on each curve line, read from the retriever itself so the line cannot name another candidate.
func (mr *Retriever) SearchCandidate() SearchCandidate { return mr.config.Search.effective() }

// ftsQuery turns the question into the FTS5 query of this retriever's candidate. Every keyword leg
// of retrieval builds its query here, so a candidate changes all of them at once.
func (mr *Retriever) ftsQuery(query string) string {
	if mr.config.Search.effective() == SearchKeywordAny {
		return db.AnyTermFTSQuery(query)
	}
	return db.SanitizeFTSQuery(query)
}

// ftsRankOrder is the ORDER BY of the keyword legs that had none. C1 keeps their unordered LIMIT,
// so its runs stay the baseline; C2 ranks by bm25, because an any-term match without a ranking
// returns an arbitrary 20 of many rows.
func (mr *Retriever) ftsRankOrder() string {
	if mr.config.Search.effective() == SearchKeywordAny {
		return `
				 ORDER BY bm25(memory_fts)`
	}
	return ""
}

// hybridSearch is db.HybridSearchScoped with this retriever's candidate query and the scope of ctx.
func (mr *Retriever) hybridSearch(ctx context.Context, query string, limit int, weight float64) []db.VectorSearchResult {
	return db.HybridSearchFTS(ctx, mr.store, mr.ftsQuery(query), limit, weight, ScopeFiltersFrom(ctx))
}

// EmbeddingVersion is the version of the query embedder, or "" when retrieval runs without one.
// The recall evaluation records it: an embedder changes the retrieval mode and the episodic order,
// so runs with and without one do not compare.
func (mr *Retriever) EmbeddingVersion() string {
	if mr.embedClient == nil {
		return ""
	}
	return mr.embedClient.CurrentEmbeddingVersion()
}
