package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// get_tool_list ranks the catalog by cosine similarity between the query and each tool
// descriptor's embedding. The benchmark registry never embedded its descriptors, so every
// bench turn abstained with no_descriptor_embeddings and served the catalog unranked. Recorded
// on the hosts (turn_diagnostic_events, event tool_catalog_ranked): arnold 110, vince 73 and
// loyd 48 abstains, all on bench turns and none on daemon turns, which embed at boot. The
// TOOL_USE score therefore measured a ranking the daemon never serves.
//
// The descriptors must carry vectors from the run's own embedder: a vector from another model
// has another dimension and scores 0 against every query (vecmath.CosineSimilarity).
func TestBenchmarkToolRegistry_EmbedsDescriptorsWithRunEmbedder(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "bench-tools.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := core.DefaultConfig()
	ec := llm.NewEmbeddingClient(nil)
	ctx := context.Background()

	tools, err := benchmarkToolRegistry(ctx, &cfg, store, ec)
	if err != nil {
		t.Fatalf("benchmark tool registry: %v", err)
	}
	query, err := ec.EmbedSingle(ctx, "list the files in the workspace", llm.TaskSearchQuery)
	if err != nil {
		t.Fatal(err)
	}
	descriptors := tools.Descriptors()
	if len(descriptors) == 0 {
		t.Fatal("benchmark registry has no descriptors")
	}
	for _, d := range descriptors {
		if len(d.Embedding) != len(query) {
			t.Errorf("descriptor %q: embedding dim %d, query dim %d; get_tool_list cannot rank it", d.Name, len(d.Embedding), len(query))
		}
	}
}
