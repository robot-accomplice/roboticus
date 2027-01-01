package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// ngramEmbedClient returns an embedding client using the local n-gram fallback
// (no network calls, deterministic, suitable for testing).
func ngramEmbedClient() *llm.EmbeddingClient {
	return llm.NewEmbeddingClient(nil)
}

func TestIngestTurn_GeneratesEpisodicEmbedding(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	mgr.SetEmbeddingClient(ngramEmbedClient())

	sess := session.New(db.NewID(), "test-agent", "test-scope")
	sess.AddUserMessage("deploy the app")
	sess.AddToolResult("call-1", "bash", `{"status": "deployed"}`, false)
	sess.AddAssistantMessage("Deployment complete.", nil)

	mgr.IngestTurn(context.Background(), sess)

	// Verify episodic embedding was created.
	var count int
	err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM embeddings WHERE source_table = 'episodic_memory'`).Scan(&count)
	if err != nil {
		t.Fatalf("query embeddings: %v", err)
	}
	if count < 1 {
		t.Errorf("expected at least 1 episodic embedding, got %d", count)
	}
}

func TestSemanticWriteGeneratesEmbedding(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	mgr.SetEmbeddingClient(ngramEmbedClient())

	mgr.storeSemanticMemory(context.Background(), "session_summary", "s1", "The principal flies home from Funchal on 2026-12-12.", ProvenanceObserved)

	var count int
	err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM embeddings WHERE source_table = 'semantic_memory'`).Scan(&count)
	if err != nil {
		t.Fatalf("query embeddings: %v", err)
	}
	if count < 1 {
		t.Errorf("expected at least 1 semantic embedding, got %d", count)
	}
}

// A long reasoning reply is the assistant's prose, not a fact (issue #32): a turn must not store it
// as semantic memory, where recall would serve it as something the principal said.
func TestIngestTurn_StoresNoReplyAsSemanticMemory(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)

	sess := session.New(db.NewID(), "test-agent", "test-scope")
	sess.AddUserMessage("explain the architecture")
	sess.AddAssistantMessage("The system uses a five-tier memory architecture derived from cognitive science. "+
		"Working memory holds session-scoped context. Episodic memory stores event logs.", nil)
	mgr.IngestTurn(context.Background(), sess)

	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM semantic_memory`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("semantic rows after a reasoning turn = %d, want 0", count)
	}
}

func TestIngestTurn_NoEmbeddingWithoutClient(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	// Deliberately NOT setting embedClient.

	sess := session.New(db.NewID(), "test-agent", "test-scope")
	sess.AddUserMessage("deploy the app")
	sess.AddToolResult("call-1", "bash", `{"status": "ok"}`, false)
	sess.AddAssistantMessage("Done.", nil)

	mgr.IngestTurn(context.Background(), sess)

	var count int
	err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM embeddings WHERE source_table IN ('episodic_memory', 'semantic_memory')`).Scan(&count)
	if err != nil {
		t.Fatalf("query embeddings: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0 embeddings without client, got %d", count)
	}
}

func TestEmbedAndStore_BlobRoundTrip(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := NewManager(DefaultConfig(), store)
	mgr.SetEmbeddingClient(ngramEmbedClient())
	ctx := context.Background()

	// Store a known text.
	content := "test embedding content for round trip verification"
	mgr.embedAndStore(ctx, "episodic_memory", "test-id-1", content)

	// Read back the blob and verify it decodes correctly.
	var blob []byte
	err := store.QueryRowContext(ctx,
		`SELECT embedding_blob FROM embeddings WHERE source_id = 'test-id-1'`).Scan(&blob)
	if err != nil {
		t.Fatalf("read back embedding: %v", err)
	}

	decoded := db.BlobToEmbedding(blob)
	if len(decoded) == 0 {
		t.Fatal("decoded embedding is empty")
	}

	// Generate the expected embedding directly and compare.
	expected, err := ngramEmbedClient().EmbedSingle(ctx, content, llm.TaskClustering)
	if err != nil {
		t.Fatalf("embed expected: %v", err)
	}

	if len(decoded) != len(expected) {
		t.Fatalf("dimension mismatch: got %d, expected %d", len(decoded), len(expected))
	}

	for i := range decoded {
		delta := decoded[i] - expected[i]
		if delta > 1e-6 || delta < -1e-6 {
			t.Errorf("dimension %d: got %f, expected %f (delta %e)", i, decoded[i], expected[i], delta)
		}
	}
}

func TestRetrieveEpisodic_UsesPrecomputedEmbeddings(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := ngramEmbedClient()

	// Seed an episodic entry with its embedding.
	entryID := db.NewID()
	content := "the deployment to production server failed with permission denied"
	_, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content) VALUES (?, 'tool_event', ?)`,
		entryID, content)
	if err != nil {
		t.Fatalf("seed episodic: %v", err)
	}

	// Generate and store the embedding.
	vec, err := ec.EmbedSingle(ctx, content, llm.TaskClustering)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	blob := db.EmbeddingToBlob(vec)
	_, err = store.ExecContext(ctx,
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions)
		 VALUES (?, 'episodic_memory', ?, ?, ?, ?)`,
		db.NewID(), entryID, content[:50], blob, len(vec))
	if err != nil {
		t.Fatalf("seed embedding: %v", err)
	}

	// Create retriever with embedding client.
	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	retriever.SetEmbeddingClient(ec)

	// Retrieve with a semantically related query.
	queryVec, _ := ec.EmbedSingle(ctx, "production deployment error", llm.TaskClustering)
	result := retriever.retrieveEpisodic(ctx, "production deployment error", queryVec, 500, 0)

	if result == "" {
		t.Error("expected non-empty episodic retrieval result")
	}
	// The result should contain our seeded content.
	if !contains(result, "deployment") {
		t.Errorf("result should contain 'deployment', got: %s", result)
	}
}

func TestConsolidation_BackfillsEmbeddings(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed episodic entries WITHOUT embeddings (simulating pre-pipeline entries).
	topics := []string{"alpha", "beta", "gamma", "delta", "epsilon"}
	for i := 0; i < 5; i++ {
		_, err := store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content) VALUES (?, 'test', ?)`,
			db.NewID(), "distinct episodic backfill topic "+topics[i]+" verification entry")
		if err != nil {
			t.Fatalf("seed episodic %d: %v", i, err)
		}
	}

	// Verify no embeddings exist yet.
	var countBefore int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM embeddings WHERE source_table = 'episodic_memory'`).Scan(&countBefore)
	if countBefore != 0 {
		t.Fatalf("expected 0 embeddings before backfill, got %d", countBefore)
	}

	// Run consolidation with embed client.
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.EmbedClient = ngramEmbedClient()
	report := pipe.Run(ctx, store)

	if report.EmbeddingsBackfill < 1 {
		t.Errorf("expected at least 1 backfilled embedding, got %d", report.EmbeddingsBackfill)
	}

	// Verify embeddings now exist.
	var countAfter int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM embeddings WHERE source_table = 'episodic_memory'`).Scan(&countAfter)
	if countAfter == 0 {
		t.Error("expected embeddings after backfill, got 0")
	}
	if countAfter != 5 {
		t.Errorf("expected 5 backfilled embeddings, got %d", countAfter)
	}
}

func TestLoadStoredEmbeddings_BulkLoad(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := ngramEmbedClient()

	// Seed 3 entries with embeddings.
	ids := make([]string, 3)
	for i := 0; i < 3; i++ {
		ids[i] = db.NewID()
		content := "test content number " + string(rune('A'+i))
		vec, _ := ec.EmbedSingle(ctx, content, llm.TaskClustering)
		blob := db.EmbeddingToBlob(vec)
		_, _ = store.ExecContext(ctx,
			`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
			 VALUES (?, 'episodic_memory', ?, ?, ?, ?, ?)`,
			db.NewID(), ids[i], content, blob, len(vec), ec.CurrentEmbeddingVersion())
	}

	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	result := retriever.loadStoredEmbeddings(ctx, "episodic_memory", ec.CurrentEmbeddingVersion(), ids)

	if len(result) != 3 {
		t.Errorf("expected 3 loaded embeddings, got %d", len(result))
	}
	for _, id := range ids {
		if _, ok := result[id]; !ok {
			t.Errorf("missing embedding for id %s", id)
		}
	}
}

func TestLoadStoredEmbeddings_MissingSomeIDs(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := ngramEmbedClient()

	// Seed only 1 of 3 IDs.
	realID := db.NewID()
	vec, _ := ec.EmbedSingle(ctx, "real content", llm.TaskClustering)
	blob := db.EmbeddingToBlob(vec)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
		 VALUES (?, 'episodic_memory', ?, 'real', ?, ?, ?)`,
		db.NewID(), realID, blob, len(vec), ec.CurrentEmbeddingVersion())

	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	result := retriever.loadStoredEmbeddings(ctx, "episodic_memory", ec.CurrentEmbeddingVersion(), []string{realID, "fake-1", "fake-2"})

	if len(result) != 1 {
		t.Errorf("expected 1 loaded embedding (2 missing), got %d", len(result))
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsSubstr(s, substr))
}

func containsSubstr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// Regression (review Finding 1): the primary embedAndStore write path must tag
// the vector with the current embedding_version, so the version-gated backfill
// does NOT treat freshly-ingested vectors as stale and re-embed/clobber them.
func TestEmbedAndStore_TagsCurrentVersionAndBackfillSkips(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ec := ngramEmbedClient()
	mgr := NewManager(DefaultConfig(), store)
	mgr.SetEmbeddingClient(ec)

	// Seed an episodic row so the backfill SELECT can see the entry, then store
	// its vector via the primary path.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES ('ep-x', 'fact', 'the sky is blue', 5, 'active')`)
	mgr.embedAndStore(ctx, "episodic_memory", "ep-x", "the sky is blue")

	want := ec.CurrentEmbeddingVersion()
	var ver string
	if err := store.QueryRowContext(ctx,
		`SELECT embedding_version FROM embeddings WHERE source_table='episodic_memory' AND source_id='ep-x'`).Scan(&ver); err != nil {
		t.Fatalf("scan version: %v", err)
	}
	if ver != want {
		t.Fatalf("embedAndStore wrote version %q, want %q", ver, want)
	}

	// A consolidation backfill must NOT re-embed it (already current version).
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.EmbedClient = ec
	r := pipe.Run(ctx, store)
	if r.EmbeddingsBackfill != 0 {
		t.Fatalf("current-version vector was needlessly re-embedded: backfilled=%d", r.EmbeddingsBackfill)
	}
}

// TestRetrieveEpisodic_PromotedFallbackWhenActiveEmpty reproduces M1: recall filtered
// memory_state='active' on every leg, but consolidation leaves only ~4% active (most
// are 'promoted' to semantic). When the active legs find nothing, a valuable promoted
// memory must still be recoverable — otherwise "what do you remember?" returns the
// dominant "no stored memories" miss even though the store is full.
func TestRetrieveEpisodic_PromotedFallbackWhenActiveEmpty(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// A valuable memory that has been PROMOTED (consolidated up) — no active episodics.
	_, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES (?, 'fact', 'the operator deploys the aegis chain to the gcc islamic finance network', 8, 'promoted')`,
		db.NewID())
	if err != nil {
		t.Fatal(err)
	}

	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	out := retriever.retrieveEpisodic(ctx, "aegis chain deployment", nil, 500, 1)
	if !strings.Contains(out, "aegis chain") {
		t.Fatalf("promoted memory must be recoverable when active recall is empty (M1); got %q", out)
	}
}

// TestRetrieveEpisodic_DurableRecallIsFirstClass: a query-relevant PROMOTED (durable)
// memory must be recalled even when active content also matches — durable memory is
// ~80% of the store and must not be ignored (only surfaced as an empty-only fallback).
func TestRetrieveEpisodic_DurableRecallIsFirstClass(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	// An active memory on an unrelated topic + a durable (promoted) memory on-topic.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES (?, 'fact', 'the weather today is sunny and mild', 5, 'active')`, db.NewID())
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES (?, 'fact', 'the operator prefers the aegis chain for gcc islamic finance settlement', 8, 'promoted')`, db.NewID())

	out := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store).
		retrieveEpisodic(ctx, "aegis chain settlement", nil, 500, 2)
	if !strings.Contains(out, "aegis chain") {
		t.Fatalf("query-relevant durable memory must be recalled first-class, not only when active is empty; got %q", out)
	}
}
