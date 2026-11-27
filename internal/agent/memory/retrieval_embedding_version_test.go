package memory

import (
	"context"
	"testing"

	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/testutil"
)

// The episodic rerank blends cosine similarity between the query vector and each candidate's
// stored vector. A stored vector from another embedding model lives in another vector space, so
// its similarity to the query is meaningless: a 768-dim nomic vector against a 128-dim n-gram
// query scores 0, and two models with equal dimensions score noise. KOP-417 recorded exactly
// that: bench queries embedded on the n-gram floor ranked against a nomic corpus. The rerank must
// load only vectors written under the query's embedding_version.
func TestLoadStoredEmbeddings_OnlyQueryEmbeddingVersion(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := ngramEmbedClient()
	queryVersion := ec.CurrentEmbeddingVersion()
	const otherModelVersion = "nomic-embed-text|search_prefix|ollama-0.5"

	vec, err := ec.EmbedSingle(ctx, "deploy the app", llm.TaskSearchDocument)
	if err != nil {
		t.Fatal(err)
	}
	sameModel, otherModel := db.NewID(), db.NewID()
	for id, version := range map[string]string{sameModel: queryVersion, otherModel: otherModelVersion} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
			 VALUES (?, 'episodic_memory', ?, 'deploy the app', ?, ?, ?)`,
			db.NewID(), id, db.EmbeddingToBlob(vec), len(vec), version); err != nil {
			t.Fatal(err)
		}
	}

	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	got := retriever.loadStoredEmbeddings(ctx, "episodic_memory", queryVersion, []string{sameModel, otherModel})

	if _, ok := got[sameModel]; !ok {
		t.Error("vector written under the query's embedding_version was not loaded")
	}
	if _, ok := got[otherModel]; ok {
		t.Errorf("vector written under %q was loaded for a %q query; it must never rank against it", otherModelVersion, queryVersion)
	}
}
