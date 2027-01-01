// KOP-434: sessions.created_at holds INTEGER epoch ms since migration 199. The retriever read it
// as a "2006-01-02 15:04:05" string, so the parse failed for every session and the age silently
// fell back to the 10-minute default. A brand-new session was therefore never treated as recent,
// and recall used the wrong retrieval mode from the first message onward.
package memory

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

func TestSelectMode_FreshSessionIsTreatedAsRecent(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "sessionage.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	if err := db.NewSessionRepository(store).CreateSession(ctx, "sess-age-1", "agent-1", "scope-1"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	r := NewRetriever(RetrievalConfig{}, TierBudget{}, store)
	r.SetEmbeddingClient(llm.NewEmbeddingClient(nil))

	// Empty query so no embedding call is made; only the mode decision matters here.
	mode, _ := r.selectModeAndEmbedding(ctx, "sess-age-1", "", 0)
	if mode != RetrievalRecency {
		t.Fatalf("mode = %v, want %v; a session created moments ago is under the 5-minute recency threshold", mode, RetrievalRecency)
	}
}
