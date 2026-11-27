package db

import (
	"context"
	"math"
	"testing"
)

// Production retrieval never attached a vector index, so every hybrid search
// result has been FTS-only: the BM25 score normalized to 1/(1-bm25) and then
// scaled by (1 - hybridWeight). Downstream tier scoring and thresholds were
// tuned against that scaled value. Removing the dead vector index must not
// change it, so this test pins the exact score for a fixed fixture.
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
	wantFTS := 1.0 / (1.0 - bm25)

	for _, weight := range []float64{0, 0.3, 0.5} {
		results := HybridSearch(ctx, store, query, []float32{1, 0, 0}, 10, weight, nil)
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
