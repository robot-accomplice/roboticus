package memory

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// Architecture fitness functions — these tests enforce structural invariants
// that prevent regression of the memory framework improvements.
//
// Seven "Must compile — proves the field exists" tests were removed here. Each constructed a value,
// touched a field, and asserted nothing, so none could go red at runtime. They were also redundant:
// every field they guarded (SetEmbeddingClient, SetCompleter, EmbedClient, Distiller, RetrievalMode,
// ScoreSpread, Superseded and the rest) has between 3 and 36 references in production code, so the
// COMPILER already fails the build if one is removed. A test that restates a compile error as
// runtime coverage makes a path look tested that no test touches.
//
// If a field ever exists ONLY to satisfy a test like that, the finding is that the field is dead --
// not that it needs a guard.

func TestArchitecture_FTSHasUpdateTriggers(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	var count int
	err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name LIKE '%_fts_au'`).Scan(&count)
	if err != nil {
		t.Fatalf("query triggers: %v", err)
	}
	if count < 2 {
		t.Errorf("expected at least 2 FTS UPDATE triggers (*_fts_au), found %d", count)
	}
}

func TestArchitecture_EmbeddingsTableExists(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Verify the embeddings table exists and has the expected columns.
	var count int
	err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('embeddings') WHERE name IN ('source_table', 'source_id', 'embedding_blob', 'dimensions')`).Scan(&count)
	if err != nil {
		t.Fatalf("query embeddings schema: %v", err)
	}
	if count < 4 {
		t.Errorf("embeddings table missing expected columns, found %d/4", count)
	}
}

func TestArchitecture_MemoryIndexTableExists(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	var count int
	err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('memory_index') WHERE name IN ('source_table', 'source_id', 'summary', 'confidence')`).Scan(&count)
	if err != nil {
		t.Fatalf("query memory_index schema: %v", err)
	}
	if count < 4 {
		t.Errorf("memory_index table missing expected columns, found %d/4", count)
	}
}

func TestArchitecture_AdaptiveBudgetRedistributes(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed only episodic data — other tiers empty.
	for i := 0; i < 10; i++ {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content) VALUES (?, 'test', ?)`,
			db.NewID(), "test entry for adaptive budget architecture verification")
	}
	sessionID := db.NewID()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'test', 'active')`, sessionID)

	retriever := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	_, metrics := retriever.RetrieveWithMetrics(ctx, sessionID, "test", 2048)

	// With empty procedural and relationship tiers, the adaptive budget should
	// still produce a reasonable utilization.
	if metrics.EpisodicCount == 0 {
		t.Error("expected episodic entries in result")
	}
	// The mode should be set (not empty).
	if metrics.RetrievalMode == "" {
		t.Error("retrieval mode should be populated")
	}
}
