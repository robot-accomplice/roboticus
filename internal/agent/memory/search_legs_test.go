package memory

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// WHY. C4 is meant to favour a row that both legs find. With equal weights, the first row of both
// legs scores 1, and a row found by one leg alone scores that leg's weight.
func TestMergeByRRF_RowFoundByBothLegsRanksFirst(t *testing.T) {
	kw := []db.VectorSearchResult{{SourceTable: "t", SourceID: "kw-only", FTSScore: 1, BM25: -3}, {SourceTable: "t", SourceID: "both", FTSScore: 0.8, BM25: -2}}
	vec := []db.VectorSearchResult{{SourceTable: "t", SourceID: "both", Cosine: 0.9}, {SourceTable: "t", SourceID: "vec-only", Cosine: 0.8}}
	got := mergeByRRF(kw, vec, 0.5, core.DefaultMemoryRRFK)
	if got[0].SourceID != "both" || got[0].FTSScore != 0.8 || got[0].Cosine != 0.9 {
		t.Fatalf("want the row of both legs first, with both leg scores kept: %+v", got)
	}
	if got[1].SourceID != "kw-only" || got[1].Similarity != 0.5 {
		t.Fatalf("want the first keyword-only row at the keyword weight 0.5: %+v", got[1])
	}
	if len(got) != 3 {
		t.Fatalf("want every row of both legs, got %d", len(got))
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

// WHY. With a full vector leg, a cut after the merge dropped every keyword-only row, because at
// weight 0.7 the best keyword-only score (0.30) is below the last vector score (0.53). A row only
// the keyword leg finds must reach the tier ranking.
func TestMergeByRRF_KeywordOnlyRowSurvivesAFullVectorLeg(t *testing.T) {
	var vec []db.VectorSearchResult
	for i := range 20 {
		vec = append(vec, db.VectorSearchResult{SourceTable: "t", SourceID: "vec-" + string(rune('a'+i)), Cosine: 0.6})
	}
	kw := []db.VectorSearchResult{{SourceTable: "t", SourceID: "answer", FTSScore: 1, BM25: -5}}
	for _, r := range mergeByRRF(kw, vec, 0.7, core.DefaultMemoryRRFK) {
		if r.SourceID == "answer" {
			return
		}
	}
	t.Fatal("the keyword-only row was dropped by the merge")
}
