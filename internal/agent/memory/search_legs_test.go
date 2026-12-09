package memory

import (
	"testing"

	"kopos/internal/core"
	"kopos/internal/db"
)

// WHY. C4 is meant to favour a row that both legs find. With equal weights, the first row of both
// legs scores 1, and a row found by one leg alone scores that leg's weight.
func TestMergeByRRF_RowFoundByBothLegsRanksFirst(t *testing.T) {
	kw := []db.VectorSearchResult{{SourceTable: "t", SourceID: "kw-only", FTSScore: 1, BM25: -3}, {SourceTable: "t", SourceID: "both", FTSScore: 0.8, BM25: -2}}
	vec := []db.VectorSearchResult{{SourceTable: "t", SourceID: "both", Cosine: 0.9}, {SourceTable: "t", SourceID: "vec-only", Cosine: 0.8}}
	got := mergeByRRF(kw, vec, 0.5, core.DefaultMemoryRRFK, 10)
	if got[0].SourceID != "both" || got[0].FTSScore != 0.8 || got[0].Cosine != 0.9 {
		t.Fatalf("want the row of both legs first, with both leg scores kept: %+v", got)
	}
	if got[1].SourceID != "kw-only" || got[1].Similarity != 0.5 {
		t.Fatalf("want the first keyword-only row at the keyword weight 0.5: %+v", got[1])
	}
	if len(mergeByRRF(kw, vec, 0.5, core.DefaultMemoryRRFK, 2)) != 2 {
		t.Fatal("want the limit applied after the merge")
	}
}

// WHY. Each candidate must rank episodes by its own leg: C3 by cosine even when a keyword leg
// found another row, C4 by both ranks.
func TestEpisodicRelevance_FollowsTheCandidate(t *testing.T) {
	cands := []episodicCandidate{{id: "kw", fts: 3}, {id: "vec", vec: 0.9}, {id: "both", fts: 2, vec: 0.8}}
	rel := func(c SearchCandidate) []float64 {
		mr := NewRetriever(RetrievalConfig{Search: c}, DefaultTierBudget(), nil)
		return mr.episodicRelevance(cands, 0.5)
	}
	if r := rel(SearchKeywordAny); r[0] != 1 || r[1] != 0 {
		t.Fatalf("C2: want keyword strength only, got %v", r)
	}
	if r := rel(SearchVectorExact); r[1] != 1 || r[0] != 0 {
		t.Fatalf("C3: want cosine only, got %v", r)
	}
	if r := rel(SearchHybridRRF); r[2] != 1 || r[0] >= 1 || r[1] >= 1 {
		t.Fatalf("C4: want the row of both legs first, got %v", r)
	}
}
