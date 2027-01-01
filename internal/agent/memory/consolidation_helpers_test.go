// Code organization: test file split by responsibility (~500-line cap).
package memory

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/db"
)

func seedEpisodic(t *testing.T, store *db.Store, id, classification, content string, importance int, createdAt string) {
	t.Helper()
	ctx := context.Background()
	_, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state, created_at)
		 VALUES (?, ?, ?, ?, 'active', ?)`,
		id, classification, content, importance, createdAt)
	if err != nil {
		t.Fatalf("seed episodic: %v", err)
	}
}

func seedSemantic(t *testing.T, store *db.Store, id, category, key, value string, confidence float64, updatedAt string) {
	t.Helper()
	ctx := context.Background()
	_, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, updated_at)
		 VALUES (?, ?, ?, ?, ?, 'active', ?)`,
		id, category, key, value, confidence, updatedAt)
	if err != nil {
		t.Fatalf("seed semantic: %v", err)
	}
}

func seedEmbedding(t *testing.T, store *db.Store, id, sourceTable, sourceID string) {
	t.Helper()
	ctx := context.Background()
	_, err := store.ExecContext(ctx,
		`INSERT INTO embeddings (id, source_table, source_id, content_preview)
		 VALUES (?, ?, ?, 'preview')`,
		id, sourceTable, sourceID)
	if err != nil {
		t.Fatalf("seed embedding: %v", err)
	}
}

func nowStr() string {
	return time.Now().UTC().Format("2006-01-02 15:04:05")
}

func daysAgo(n int) string {
	return time.Now().UTC().Add(-time.Duration(n) * 24 * time.Hour).Format("2006-01-02 15:04:05")
}
