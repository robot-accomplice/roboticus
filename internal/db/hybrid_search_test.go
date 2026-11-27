package db

import (
	"context"
	"testing"
)

func seedFTSEntry(t *testing.T, store *Store, id, classification, content string) {
	t.Helper()
	ctx := context.Background()
	// Insert into episodic_memory — triggers auto-populate memory_fts.
	_, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance)
		 VALUES (?, ?, ?, 5)`, id, classification, content)
	if err != nil {
		t.Fatalf("seedFTSEntry(%s): %v", id, err)
	}
}

func TestHybridSearch_FTSOnly(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	seedFTSEntry(t, store, "e1", "fact", "the quick brown fox jumps over the lazy dog")
	seedFTSEntry(t, store, "e2", "fact", "a slow red cat sits on the warm mat")

	// hybridWeight=0 means FTS only, no vector.
	results := HybridSearch(ctx, store, "quick brown fox", 10, 0.0)
	if len(results) == 0 {
		t.Fatal("expected FTS results for 'quick brown fox'")
	}
	if results[0].SourceID != "e1" {
		t.Errorf("expected e1 as top FTS result, got %s", results[0].SourceID)
	}
	if results[0].Similarity <= 0 {
		t.Errorf("expected positive BM25-derived score, got %f", results[0].Similarity)
	}
}

func TestHybridSearch_BM25ScoresVaryByRelevance(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// One doc is highly relevant (all matching terms), one barely matches.
	seedFTSEntry(t, store, "e1", "fact", "fox brown quick jumps lazy dog")
	seedFTSEntry(t, store, "e2", "fact", "the weather is nice outside today in summer")

	results := HybridSearch(ctx, store, "fox brown quick", 10, 0.0)
	if len(results) == 0 {
		t.Fatal("expected at least 1 result")
	}
	// Only e1 matches the query — e2 has no matching terms.
	if results[0].SourceID != "e1" {
		t.Errorf("expected e1 (matching terms) to rank first, got %s", results[0].SourceID)
	}
	// BM25 scores should be positive after normalization.
	if results[0].Similarity <= 0 {
		t.Errorf("expected positive BM25-derived score, got %f", results[0].Similarity)
	}
}

func TestHybridSearch_EmptyQuery(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	results := HybridSearch(ctx, store, "", 10, 0.5)
	if len(results) != 0 {
		t.Errorf("expected 0 results for empty query with no vector, got %d", len(results))
	}
}

func TestHybridSearch_LimitZero(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	results := HybridSearch(ctx, store, "anything", 0, 0.5)
	if results != nil {
		t.Errorf("expected nil for limit=0, got %v", results)
	}
}

func TestSanitizeFTSQuery_RemovesOperators(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"hello world", `"hello" "world"`},
		{"", ""},
		{"  ", ""},
		{`hello "world"`, `"hello" "world"`},
		{"AND OR NOT", ""},
		{"foo AND bar", `"foo" "bar"`},
		{"test*query", `"testquery"`},
		{"(grouped)", `"grouped"`},
	}
	for _, tt := range tests {
		got := SanitizeFTSQuery(tt.input)
		if got != tt.want {
			t.Errorf("SanitizeFTSQuery(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

// The vector leg is gone: a weight of 1.0 used to mean "vector only". It now
// leaves no lexical share, so the search must return nothing rather than unscaled FTS rows.
func TestHybridSearch_FullVectorWeightReturnsNothing(t *testing.T) {
	store := openTestStore(t)
	seedFTSEntry(t, store, "e1", "fact", "test content for weight extremes")
	if got := HybridSearch(context.Background(), store, "test content", 10, 1.0); got != nil {
		t.Fatalf("weight 1.0 returned %d rows; want nil", len(got))
	}
}
