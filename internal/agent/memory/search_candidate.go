package memory

import (
	"fmt"
	"sort"
	"strings"
)

// WHY. The memory search bake-off (docs/decisions/2026-12-09-memory-search.md) measures each
// search candidate through the same retrieval a turn uses, on the same store copy and the same
// cases. A candidate is selected by name in RetrievalConfig.Search, so every candidate runs behind
// one setting and shares the fuser, the reranker and the age handling. The setting is experimental:
// it is set only by `roboticus memory recall-eval --leg`, never by the daemon configuration, until the
// bake-off decides.

// SearchCandidate names the search mechanism retrieval uses to find candidate rows.
type SearchCandidate string

// SearchCurrent is candidate C1: FTS5 with every word of the question required, the recency leg,
// and the cosine reorder of episodic candidates.
const SearchCurrent SearchCandidate = "current"

// SearchKeywordAny is candidate C2: function words dropped, any content term matches as a prefix,
// rows ranked by bm25 (db.AnyTermFTSQuery).
const SearchKeywordAny SearchCandidate = "keyword-any"

// SearchVectorExact is candidate C3: exact cosine of the query vector against every stored vector of
// the searched tiers (db.VectorSearch), in place of the keyword legs.
const SearchVectorExact SearchCandidate = "vector-exact"

// SearchHybridRRF is candidate C4: the C2 keyword leg and the C3 vector leg both run, and their
// ranks are merged by weighted reciprocal rank fusion.
const SearchHybridRRF SearchCandidate = "hybrid-rrf"

// SearchDefault is the candidate retrieval runs when none is named: C4, chosen by the memory
// search bake-off on 2026-12-09 (docs/decisions/2026-12-09-memory-search.md).
const SearchDefault = SearchHybridRRF

// SearchQueryExpansion is candidate C7: a model adds search terms and aliases to the question
// before the C2 keyword leg. It costs one model call per retrieval.
const SearchQueryExpansion SearchCandidate = "query-expansion"

// searchCandidates maps each built candidate to its ID in the decision record. A candidate is
// added here when its leg is built, so --leg cannot select one that does not exist.
var searchCandidates = map[SearchCandidate]string{
	SearchCurrent:        "C1",
	SearchKeywordAny:     "C2",
	SearchVectorExact:    "C3",
	SearchHybridRRF:      "C4",
	SearchQueryExpansion: "C7",
}

// ParseSearchCandidate returns the candidate with this name. An empty name is SearchDefault.
func ParseSearchCandidate(name string) (SearchCandidate, error) {
	if name == "" {
		return SearchDefault, nil
	}
	c := SearchCandidate(name)
	if _, ok := searchCandidates[c]; !ok {
		return "", fmt.Errorf("unknown search candidate %q (built: %s)", name, strings.Join(builtSearchCandidates(), ", "))
	}
	return c, nil
}

// effective returns the candidate, with the empty value read as SearchDefault.
func (c SearchCandidate) effective() SearchCandidate {
	if c == "" {
		return SearchDefault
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

// EmbeddingVersion is the version of the query embedder, or "" when retrieval runs without one.
// The recall evaluation records it: an embedder changes the retrieval mode and the episodic order,
// so runs with and without one do not compare.
func (mr *Retriever) EmbeddingVersion() string {
	if mr.embedClient == nil {
		return ""
	}
	return mr.embedClient.CurrentEmbeddingVersion()
}
