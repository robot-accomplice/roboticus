package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// The "Previously:" line carries the newest session summary into a new session. updated_at has
// whole-second resolution, so two sessions that end in the same second tie. Without a tiebreak
// SQLite returned either summary, and the recall evaluation passed or failed by timing (local CI,
// 2026-12-15). The later write must win: it is the newer session.
func TestPreviouslyLineTieGoesToTheLaterSummary(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	for _, row := range []struct{ id, value string }{
		{"ss-first", "Earlier session: the hotel is the Kestrel Inn."},
		{"ss-second", "Later session: the printer jams on A3 paper."},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value, created_at, updated_at)
			 VALUES (?, 'session_summary', ?, ?, '2026-12-14 10:00:00', '2026-12-14 10:00:00')`,
			row.id, row.id, row.value); err != nil {
			t.Fatal(err)
		}
	}
	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	got := mr.retrieveWorkingMemory(ctx, "new-session", "", 500)
	if !strings.Contains(got, "Later session") {
		t.Fatalf("Previously line = %q, want the later of two summaries with equal updated_at", got)
	}
}
