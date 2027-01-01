package memory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// KOP-455: vectors from different embedding versions live in different vector spaces, so their
// cosine similarity is noise. The two rows below hold IDENTICAL numbers under two versions: a
// pass that compares across versions puts them in one cluster (cosine 1.0). They must never share
// a cluster, however close the numbers are.
func TestClusterMemories_NeverComparesAcrossEmbeddingVersions(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seed := func(id, version string, vec []float32) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO embeddings (source_table, source_id, embedding_blob, dimensions, content_preview, embedding_version)
			 VALUES ('semantic_memory', ?, ?, ?, 'renewal contract terms', ?)`,
			id, db.EmbeddingToBlob(vec), len(vec), version); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	seed("old-1", "ngram|v1|", []float32{1, 0, 0})
	seed("old-2", "ngram|v1|", []float32{0.99, 0.1, 0})
	seed("new-1", "nomic|v1|", []float32{1, 0, 0})
	seed("new-2", "nomic|v1|", []float32{0.99, 0.1, 0})

	if _, err := ClusterMemories(ctx, store, 0.85); err != nil {
		t.Fatalf("ClusterMemories: %v", err)
	}

	rows, err := store.QueryContext(ctx,
		`SELECT cluster_id, COUNT(DISTINCT embedding_version) FROM embeddings
		  WHERE cluster_id IS NOT NULL GROUP BY cluster_id`)
	if err != nil {
		t.Fatalf("query clusters: %v", err)
	}
	defer func() { _ = rows.Close() }()
	clusters := 0
	for rows.Next() {
		var id string
		var versions int
		if err := rows.Scan(&id, &versions); err != nil {
			t.Fatalf("scan: %v", err)
		}
		clusters++
		if versions != 1 {
			t.Fatalf("cluster %s mixes %d embedding versions; vectors from different spaces were compared", id, versions)
		}
	}
	if clusters != 2 {
		t.Fatalf("want one cluster per version (2), got %d", clusters)
	}
}

// downEmbedClient is a client with a configured provider that fails every call, so Embed silently
// serves the n-gram floor while CurrentEmbeddingVersion still names the provider model.
func downEmbedClient(t *testing.T) *llm.EmbeddingClient {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(ts.Close)
	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name: "down-provider", URL: ts.URL, Format: llm.FormatOpenAI,
		EmbeddingPath: "/v1/embeddings", EmbeddingModel: "real-embed-model",
	})
	if ec.UsesFallback() {
		t.Fatal("precondition: a provider must be configured")
	}
	return ec
}

// KOP-456: a runtime fallback vector is an n-gram vector. Stored under the provider version, the
// version filter cannot remove it and it ranks against provider vectors as noise. Neither write
// path may store it; the row stays unembedded so the backfill embeds it when the provider is back.
func TestEmbedAndStore_RuntimeFallbackIsNotStoredUnderProviderVersion(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := downEmbedClient(t)
	mgr := NewManager(DefaultConfig(), store)
	mgr.SetEmbeddingClient(ec)

	mgr.embedAndStore(ctx, "episodic_memory", "ep-down", "the renewal was approved")

	var n int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM embeddings WHERE source_id = 'ep-down'`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("a fallback vector was stored under provider version %q", ec.CurrentEmbeddingVersion())
	}
}

// The backfill path has the same defect, and a worse one: it deleted the prior vector before it
// wrote the fallback. A provider outage must neither store a mislabeled vector nor destroy the
// vector the row already has.
func TestBackfill_RuntimeFallbackKeepsPriorVectorAndStoresNothing(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES ('ep-old', 'fact', 'the renewal was approved', 5, 'active')`); err != nil {
		t.Fatalf("seed episodic: %v", err)
	}
	prior := []float32{0.1, 0.2, 0.3}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO embeddings (source_table, source_id, embedding_blob, dimensions, content_preview, embedding_version)
		 VALUES ('episodic_memory', 'ep-old', ?, ?, 'the renewal was approved', 'stale|v0|')`,
		db.EmbeddingToBlob(prior), len(prior)); err != nil {
		t.Fatalf("seed prior vector: %v", err)
	}

	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.EmbedClient = downEmbedClient(t)
	if r := pipe.Run(ctx, store); r.EmbeddingsBackfill != 0 {
		t.Fatalf("backfill stored %d fallback vectors", r.EmbeddingsBackfill)
	}

	var version string
	if err := store.QueryRowContext(ctx,
		`SELECT embedding_version FROM embeddings WHERE source_id = 'ep-old'`).Scan(&version); err != nil {
		t.Fatalf("prior vector is gone after a provider outage: %v", err)
	}
	if version != "stale|v0|" {
		t.Fatalf("prior vector was replaced by version %q during a provider outage", version)
	}
}
