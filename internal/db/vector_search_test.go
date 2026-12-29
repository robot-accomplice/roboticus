package db

import (
	"context"
	"testing"
)

func seedVector(t *testing.T, store *Store, table, id, version string, vec []float32) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO embeddings (source_table, source_id, dimensions, content_preview, embedding_version, embedding_blob)
		 VALUES (?, ?, ?, '', ?, ?)`, table, id, len(vec), version, EmbeddingToBlob(vec)); err != nil {
		t.Fatal(err)
	}
}

// WHY. C3 must rank rows by meaning, compare only vectors of the query's version (another version
// is another vector space, KOP-417), and never return a row retrieval may not show.
func TestVectorSearch_NearestFirstSameVersionVisibleRowsOnly(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	for id, state := range map[string]string{"near": "active", "far": "active", "promoted": "promoted", "stale": "stale"} {
		if _, err := store.ExecContext(ctx, `INSERT INTO episodic_memory (id, classification, content, importance, memory_state) VALUES (?, 'fact', ?, 5, ?)`, id, id, state); err != nil {
			t.Fatal(err)
		}
	}
	seedVector(t, store, "episodic_memory", "near", "v1", []float32{1, 0.1})
	seedVector(t, store, "episodic_memory", "far", "v1", []float32{0.1, 1})
	seedVector(t, store, "episodic_memory", "promoted", "v1", []float32{1, 0.2})
	seedVector(t, store, "episodic_memory", "stale", "v1", []float32{1, 0})
	seedVector(t, store, "episodic_memory", "far", "v2", []float32{1, 0})

	got := VectorSearch(ctx, store, []float32{1, 0}, "v1", 10, nil, SearchPool{})
	var ids []string
	for _, r := range got {
		ids = append(ids, r.SourceID)
	}
	if len(ids) != 3 || ids[0] != "near" || ids[1] != "promoted" || ids[2] != "far" {
		t.Fatalf("want [near promoted far] (no stale row, no v2 vector), got %v", ids)
	}
	if got[0].Cosine <= got[2].Cosine || got[0].FTSScore != 0 {
		t.Fatalf("want cosine order and no keyword score: %+v", got)
	}
}
