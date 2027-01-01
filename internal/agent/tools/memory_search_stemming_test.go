package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// TestSearchMemories_MatchesMorphologicalVariant pins the memory-grounding
// seat_pref RCA: a fact stored as "my preferred airplane seat is 14C" must stay
// retrievable when the agent reformulates the query as "airplane seat
// preference". With the default unicode61 FTS tokenizer (no stemming),
// SanitizeFTSQuery makes that an implicit-AND of "airplane" "seat" "preference",
// and "preference" never matches the stored token "preferred" — so the fact is
// unretrievable and the agent (correctly but unhelpfully) abstains. Porter
// stemming unifies both to "prefer", restoring retrieval.
func TestSearchMemories_MatchesMorphologicalVariant(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance)
		 VALUES (?, 'fact', ?, 5)`,
		db.NewID(), "my preferred airplane seat is 14C"); err != nil {
		t.Fatalf("seed episodic_memory: %v", err)
	}

	results := searchMemories(ctx, store, "airplane seat preference", 10)
	for _, r := range results {
		if strings.Contains(r.Content, "14C") {
			return // found via the morphological variant — porter stemming works
		}
	}
	t.Fatalf("recall did not retrieve the seat fact via a morphological-variant query "+
		"(%d results); no-stemming FTS makes 'preference' != 'preferred'", len(results))
}
