package db

import (
	"context"
	"testing"
)

// seedScopedPair inserts one episodic row per principal with identical searchable text and the same
// embedding direction, so only the scope filter can tell them apart.
func seedScopedPair(t *testing.T, store *Store) *BruteForceIndex {
	t.Helper()
	ctx := context.Background()
	repo := NewMemoryScopeRepository(store)
	seedFTSEntry(t, store, "pa", "fact", "quarterly budget review notes")
	seedFTSEntry(t, store, "pb", "fact", "quarterly budget review notes")
	seedFTSEntry(t, store, "pn", "fact", "quarterly budget review notes")
	_ = repo.TagMemoryScope(ctx, "episodic_memory", "pa", Scope{Kind: "principal", ID: "a"})
	_ = repo.TagMemoryScope(ctx, "episodic_memory", "pb", Scope{Kind: "principal", ID: "b"})
	idx := NewBruteForceIndex(VectorIndexConfig{MinEntries: 1})
	for _, id := range []string{"pa", "pb", "pn"} {
		idx.AddEntry(VectorEntry{SourceTable: "episodic_memory", SourceID: id, ContentPreview: "budget", Embedding: []float32{1, 0, 0}})
	}
	return idx
}

func idsOf(rs []VectorSearchResult) map[string]bool {
	m := map[string]bool{}
	for _, r := range rs {
		m[r.SourceID] = true
	}
	return m
}

// The filter must hold on BOTH legs: FTS-only, vector-only and blended searches each return only
// principal:a, never principal:b and never the unscoped row.
func TestHybridSearchScoped_FilterHoldsOnEveryLeg(t *testing.T) {
	filter := []Scope{{Kind: "principal", ID: "a"}}
	for name, weight := range map[string]float64{"fts_only": 0.0, "vector_only": 1.0, "blended": 0.5} {
		t.Run(name, func(t *testing.T) {
			store := openTestStore(t)
			idx := seedScopedPair(t, store)
			got := idsOf(HybridSearchScoped(context.Background(), store, "quarterly budget review", []float32{1, 0, 0}, 10, weight, idx, filter))
			if !got["pa"] || got["pb"] || got["pn"] || len(got) != 1 {
				t.Fatalf("filtered result ids = %v; want exactly {pa}", got)
			}
		})
	}
}

// No filter: identical to HybridSearch (the unscoped path is unchanged).
func TestHybridSearchScoped_NoFilterMatchesHybridSearch(t *testing.T) {
	store := openTestStore(t)
	idx := seedScopedPair(t, store)
	ctx := context.Background()
	a := HybridSearch(ctx, store, "quarterly budget review", []float32{1, 0, 0}, 10, 0.5, idx)
	b := HybridSearchScoped(ctx, store, "quarterly budget review", []float32{1, 0, 0}, 10, 0.5, idx, nil)
	if len(a) != 3 || len(a) != len(b) {
		t.Fatalf("unscoped lens %d vs %d, want 3 each", len(a), len(b))
	}
}

// Both principals' rows would crowd out the limit if the filter ran AFTER truncation. With limit 1
// and principal:b rows scoring equally, the principal:a row must still be returned.
func TestHybridSearchScoped_FilterAppliesBeforeLimit(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	repo := NewMemoryScopeRepository(store)
	for i, id := range []string{"b1", "b2", "b3", "b4", "a1"} {
		seedFTSEntry(t, store, id, "fact", "launch checklist item")
		who := "b"
		if i == 4 {
			who = "a"
		}
		_ = repo.TagMemoryScope(ctx, "episodic_memory", id, Scope{Kind: "principal", ID: who})
	}
	got := HybridSearchScoped(ctx, store, "launch checklist", nil, 1, 0.0, nil, []Scope{{Kind: "principal", ID: "a"}})
	if len(got) != 1 || got[0].SourceID != "a1" {
		t.Fatalf("got %v; want the single principal:a row", got)
	}
}

// The vector post-filter is the one place a filter removes candidates in Go, so it is the one
// place the removals can be counted exactly. The count lets an operator see that a scoped call
// dropped candidates (and how many) when a recall comes back thin.
func TestScopedVectorSearch_CountsCandidatesTheFilterDropped(t *testing.T) {
	store := openTestStore(t)
	idx := seedScopedPair(t, store)
	ctx, counter := WithScopeDropCounter(context.Background())

	got := ScopedVectorSearch(ctx, store, idx, []float32{1, 0, 0}, 3, []Scope{{Kind: "principal", ID: "a"}})

	if ids := idsOf(got); len(ids) != 1 || !ids["pa"] {
		t.Fatalf("filtered ids = %v, want {pa}", ids)
	}
	if counter.Dropped() != 2 {
		t.Errorf("dropped = %d, want 2 (pb and the unscoped pn)", counter.Dropped())
	}
}

func TestScopedVectorSearch_NoFilterCountsNothing(t *testing.T) {
	store := openTestStore(t)
	idx := seedScopedPair(t, store)
	ctx, counter := WithScopeDropCounter(context.Background())

	ScopedVectorSearch(ctx, store, idx, []float32{1, 0, 0}, 3, nil)

	if counter.Dropped() != 0 {
		t.Errorf("dropped = %d, want 0 without a filter", counter.Dropped())
	}
}
