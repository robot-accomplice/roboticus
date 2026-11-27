package db

import (
	"context"
	"testing"
)

// seedScopedPair inserts one row per principal plus one unscoped row, all with identical searchable
// text, so only the scope filter can tell them apart.
func seedScopedPair(t *testing.T, store *Store) {
	t.Helper()
	ctx := context.Background()
	repo := NewMemoryScopeRepository(store)
	seedFTSEntry(t, store, "pa", "fact", "quarterly budget review notes")
	seedFTSEntry(t, store, "pb", "fact", "quarterly budget review notes")
	seedFTSEntry(t, store, "pn", "fact", "quarterly budget review notes")
	_ = repo.TagMemoryScope(ctx, "episodic_memory", "pa", Scope{Kind: "principal", ID: "a"})
	_ = repo.TagMemoryScope(ctx, "episodic_memory", "pb", Scope{Kind: "principal", ID: "b"})
}

func idsOf(rs []VectorSearchResult) map[string]bool {
	m := map[string]bool{}
	for _, r := range rs {
		m[r.SourceID] = true
	}
	return m
}

// The scope filter is the privacy boundary for a principal: at every weight that returns results,
// a filtered search returns only principal:a, never principal:b and never the unscoped row.
func TestHybridSearchScoped_FilterHoldsAtEveryWeight(t *testing.T) {
	filter := []Scope{{Kind: "principal", ID: "a"}}
	for name, weight := range map[string]float64{"fts_only": 0.0, "blended": 0.5} {
		t.Run(name, func(t *testing.T) {
			store := openTestStore(t)
			seedScopedPair(t, store)
			got := idsOf(HybridSearchScoped(context.Background(), store, "quarterly budget review", 10, weight, filter))
			if !got["pa"] || got["pb"] || got["pn"] || len(got) != 1 {
				t.Fatalf("filtered result ids = %v; want exactly {pa}", got)
			}
		})
	}
}

// No filter: identical to HybridSearch (the unscoped path is unchanged).
func TestHybridSearchScoped_NoFilterMatchesHybridSearch(t *testing.T) {
	store := openTestStore(t)
	seedScopedPair(t, store)
	ctx := context.Background()
	a := HybridSearch(ctx, store, "quarterly budget review", 10, 0.5)
	b := HybridSearchScoped(ctx, store, "quarterly budget review", 10, 0.5, nil)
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
	got := HybridSearchScoped(ctx, store, "launch checklist", 1, 0.0, []Scope{{Kind: "principal", ID: "a"}})
	if len(got) != 1 || got[0].SourceID != "a1" {
		t.Fatalf("got %v; want the single principal:a row", got)
	}
}
