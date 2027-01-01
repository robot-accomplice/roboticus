package memory

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"roboticus/internal/db"
)

// WHY. The tiers of one retrieval call run in parallel and all ask for the nearest rows of the
// same query. They must share one search (each search is a full vector scan), and a tier that
// asks for fewer rows must get exactly the leading rows a search of its own would return.
func TestMemoNearest_OneSearchPerCallSameRows(t *testing.T) {
	var searches atomic.Int32
	search := func(limit int) []db.VectorSearchResult {
		searches.Add(1)
		out := make([]db.VectorSearchResult, limit)
		for i := range out {
			out[i] = db.VectorSearchResult{SourceID: fmt.Sprint(i)}
		}
		return out
	}
	ctx := withVectorMemo(context.Background())
	var wg sync.WaitGroup
	got := make([][]db.VectorSearchResult, 4)
	for i, limit := range []int{20, 30, 20, 30} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = memoNearest(ctx, "v1", limit, search)
		}()
	}
	wg.Wait()
	if n := searches.Load(); n != 1 {
		t.Fatalf("want one search for four tiers, got %d", n)
	}
	if len(got[0]) != 20 || got[0][19].SourceID != "19" || len(got[1]) != 30 {
		t.Fatalf("want the leading rows: %d %d", len(got[0]), len(got[1]))
	}
	got[0][0].Similarity = 9 // a tier rescales its copy; the others must not see it
	if memoNearest(ctx, "v1", 20, search)[0].Similarity != 0 {
		t.Fatal("tiers share result storage")
	}
	if memoNearest(ctx, "v2", 20, search); searches.Load() != 2 {
		t.Fatal("another version or scope must search again")
	}
	if memoNearest(context.Background(), "v1", 20, search); searches.Load() != 3 {
		t.Fatal("without a memo on the context, every call searches")
	}
}
