package memory

import (
	"context"
	"sync"

	"roboticus/internal/db"
)

// WHY. The memory tiers of one retrieval call run in parallel, and each asks the vector leg for
// the nearest rows of the same query vector. The answer does not depend on the tier: the leg
// returns episodes and semantic facts together. Searching once per call and sharing the result
// keeps the cost at one search, and the index does not serialise the tiers on its lock (four
// searches of 32 ms became 84 ms of wall time at one year of memory). The shared result is the
// top vectorMemoLimit rows; a tier that asks for fewer gets their prefix, which is the same
// ranking, so the result is unchanged.

// vectorMemoLimit is at least the largest limit a tier passes to hybridSearch (30).
const vectorMemoLimit = 30

type vectorMemoKey struct{}

type vectorMemo struct {
	mu      sync.Mutex
	entries map[string]*vectorMemoEntry
}

type vectorMemoEntry struct {
	once    sync.Once
	results []db.VectorSearchResult
}

func withVectorMemo(ctx context.Context) context.Context {
	return context.WithValue(ctx, vectorMemoKey{}, &vectorMemo{entries: map[string]*vectorMemoEntry{}})
}

// memoNearest returns the limit nearest rows for key, searching once per retrieval call. Without
// a memo on ctx, or for a limit above vectorMemoLimit, it searches directly. Callers get a copy.
func memoNearest(ctx context.Context, key string, limit int, search func(limit int) []db.VectorSearchResult) []db.VectorSearchResult {
	memo, _ := ctx.Value(vectorMemoKey{}).(*vectorMemo)
	if memo == nil || limit > vectorMemoLimit {
		return search(limit)
	}
	memo.mu.Lock()
	e := memo.entries[key]
	if e == nil {
		e = &vectorMemoEntry{}
		memo.entries[key] = e
	}
	memo.mu.Unlock()
	e.once.Do(func() { e.results = search(vectorMemoLimit) })
	return append([]db.VectorSearchResult(nil), e.results[:min(limit, len(e.results))]...)
}
