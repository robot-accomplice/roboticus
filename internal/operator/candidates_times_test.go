// KOP-434: sessions.updated_at holds INTEGER epoch ms since migration 199. Selected unconverted,
// it reached the ranker as raw digits, so LastActive was a number string instead of a timestamp.
// Candidates are ranked by comparing LastActive lexically, and digit strings of different lengths
// compare wrongly, so the most recently active operator was not reliably ranked first.
package operator

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/db"
)

func TestDetectCandidates_LastActiveIsATimestamp(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "candidates.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	if err := db.NewSessionRepository(store).CreateSession(ctx, "sess-cand-1", "agent-1", "telegram:123"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	candidates, err := DetectCandidates(ctx, store, "agent-1")
	if err != nil {
		t.Fatalf("DetectCandidates: %v", err)
	}
	if len(candidates) == 0 {
		t.Fatal("DetectCandidates returned no candidates for a session that exists")
	}
	got := candidates[0].LastActive
	if _, err := time.Parse(time.RFC3339, got); err != nil {
		t.Fatalf("LastActive must be a timestamp that sorts correctly as text; got %q", got)
	}
}
