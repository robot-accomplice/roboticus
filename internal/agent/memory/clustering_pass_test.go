package memory

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/db"
)

// ClusterMemories runs the full pass end to end: load embeddings -> threshold-incremental grouping
// -> keyword labels -> persist. Two topically-separated groups of embeddings must yield two
// labeled clusters, and every clustered embedding must carry its cluster_id.
func TestClusterMemories_RoundTrip(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "clusters.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	seed := func(id string, vec []float32, preview string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO embeddings (source_table, source_id, embedding_blob, dimensions, content_preview, embedding_version)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			"episodic_memory", id, db.EmbeddingToBlob(vec), len(vec), preview, "test"); err != nil {
			t.Fatalf("seed embedding: %v", err)
		}
	}
	// Two well-separated topical groups.
	seed("a1", []float32{1, 0, 0, 0}, "billing invoice payment failed")
	seed("a2", []float32{0.98, 0.2, 0, 0}, "billing charge declined")
	seed("b1", []float32{0, 0, 1, 0}, "weather forecast rain tomorrow")
	seed("b2", []float32{0, 0, 0.98, 0.2}, "weather sunny warm")

	n, err := ClusterMemories(ctx, store, 0.85)
	if err != nil {
		t.Fatalf("ClusterMemories: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 clusters for two separated groups, got %d", n)
	}

	// The persisted clusters carry topical keyword labels + a member count.
	labels := map[string]int{}
	rows, err := store.QueryContext(ctx, `SELECT label, size FROM memory_clusters`)
	if err != nil {
		t.Fatalf("query clusters: %v", err)
	}
	for rows.Next() {
		var label string
		var size int
		if err := rows.Scan(&label, &size); err != nil {
			t.Fatalf("scan: %v", err)
		}
		labels[label] = size
	}
	_ = rows.Close()
	if labels["billing"] != 2 || labels["weather"] != 2 {
		t.Fatalf("clusters must be labeled by topic with 2 members each, got %+v", labels)
	}

	// Every embedding is assigned to a cluster.
	var unassigned int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM embeddings WHERE cluster_id IS NULL`).Scan(&unassigned); err != nil {
		t.Fatalf("count unassigned: %v", err)
	}
	if unassigned != 0 {
		t.Fatalf("every embedding must be assigned a cluster, %d unassigned", unassigned)
	}

	// A re-run replaces the clustering wholesale (no duplicate cluster rows accumulate).
	if _, err := ClusterMemories(ctx, store, 0.85); err != nil {
		t.Fatalf("re-run: %v", err)
	}
	var clusterRows int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_clusters`).Scan(&clusterRows); err != nil {
		t.Fatalf("count clusters: %v", err)
	}
	if clusterRows != 2 {
		t.Fatalf("re-run must replace, not accumulate: got %d cluster rows", clusterRows)
	}
}

// The consolidation clustering phase rebuilds clusters over current embeddings (best-effort).
func TestPhaseClustering(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "phase.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	seed := func(id string, vec []float32) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO embeddings (source_table, source_id, embedding_blob, dimensions, content_preview, embedding_version)
			 VALUES ('semantic_memory', ?, ?, ?, 'topic content', 'test')`,
			id, db.EmbeddingToBlob(vec), len(vec)); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	seed("s1", []float32{1, 0})
	seed("s2", []float32{0.99, 0.1})

	if n := (&ConsolidationPipeline{}).phaseClustering(ctx, store); n < 1 {
		t.Fatalf("phaseClustering must form at least one cluster, got %d", n)
	}
	var clusters int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM memory_clusters`).Scan(&clusters); err != nil {
		t.Fatalf("count: %v", err)
	}
	if clusters < 1 {
		t.Fatal("phaseClustering must persist clusters")
	}

	// Re-running with no embedding changes must skip the full-corpus rebuild (delta-gated).
	if n := (&ConsolidationPipeline{}).phaseClustering(ctx, store); n != 0 {
		t.Fatalf("phaseClustering with no embedding changes must skip rebuild, got %d", n)
	}

	// Adding a new unclustered embedding triggers a rebuild, unless a turn is in flight.
	seed("s3", []float32{0, 1})
	busy := &ConsolidationPipeline{TurnBusy: func() bool { return true }}
	if n := busy.phaseClustering(ctx, store); n != 0 {
		t.Fatalf("phaseClustering must yield when a turn is in flight, got %d", n)
	}
	if n := (&ConsolidationPipeline{}).phaseClustering(ctx, store); n < 2 {
		t.Fatalf("phaseClustering must rebuild once new embeddings arrive, got %d", n)
	}
}
