package db

import (
	"context"
	"math"
	"testing"
)

// Production retrieval never attached a vector index, so every hybrid search result is FTS-only:
// the BM25 score relative to the best hit (RelativeBM25) and scaled by (1 - hybridWeight). This test pins the
// exact score for a fixed fixture.
func TestHybridSearch_FTSScoreScaledByHybridWeight(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	seedFTSEntry(t, store, "e1", "fact", "the quick brown fox jumps over the lazy dog")
	seedFTSEntry(t, store, "e2", "fact", "a slow red cat sits on the warm mat")

	const query = "quick brown fox"
	var bm25 float64
	if err := store.QueryRowContext(ctx,
		`SELECT bm25(memory_fts) FROM memory_fts WHERE memory_fts MATCH ? AND source_id = 'e1'`,
		SanitizeFTSQuery(query)).Scan(&bm25); err != nil {
		t.Fatal(err)
	}
	wantFTS := RelativeBM25(bm25, bm25) // the only hit is the best hit

	for _, weight := range []float64{0, 0.3, 0.5} {
		results := HybridSearch(ctx, store, query, 10, weight)
		if len(results) != 1 || results[0].SourceID != "e1" {
			t.Fatalf("weight %.1f: want only e1, got %+v", weight, results)
		}
		got := results[0]
		if math.Abs(got.FTSScore-wantFTS) > 1e-12 {
			t.Errorf("weight %.1f: FTSScore = %v, want %v", weight, got.FTSScore, wantFTS)
		}
		if want := wantFTS * (1 - weight); math.Abs(got.Similarity-want) > 1e-12 {
			t.Errorf("weight %.1f: Similarity = %v, want fts*(1-w) = %v", weight, got.Similarity, want)
		}
	}
}

// WHY. bm25 is lower for a better match. The first normalization, 1/(1-bm25), gave the best match
// the lowest score, and the search kept the top `limit` by that score: when more rows matched than
// the limit, it dropped the best ones (live store copy 2026-12-09: bm25 -3.66 scored 0.215, bm25
// -1.67 scored 0.374). A better match must score higher and survive the limit.
func TestHybridSearch_BestMatchScoresHighestAndSurvivesTheLimit(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	seedFTSEntry(t, store, "best", "fact", "hike hike hike")
	seedFTSEntry(t, store, "weak", "fact", "a long note about the weather the car the hotel and one hike")
	seedFTSEntry(t, store, "other", "fact", "dinner at the harbour")

	results := HybridSearchFTS(ctx, store, AnyTermFTSQuery("hike"), 1, 0, nil, SearchPool{})
	if len(results) != 1 || results[0].SourceID != "best" {
		t.Fatalf("want the best match kept at limit 1, got %+v", results)
	}
	if RelativeBM25(-3, -3) != 1 || RelativeBM25(-1, -3) >= 1 || RelativeBM25(-1, -3) <= 0 || RelativeBM25(-1e-9, -1e-9) != 1 {
		t.Fatalf("RelativeBM25 must give the best hit 1, weaker hits less, and stay above 0")
	}
}
