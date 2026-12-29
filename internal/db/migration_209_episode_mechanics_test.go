package db

import (
	"context"
	"testing"
)

// The mechanics of a turn (tools, outcome, model, time) are diagnostics, not memory: they were the
// noise of the recall band (dreaming plan F12). Migration 209 moves them out of episodic_memory,
// and so out of the keyword index, with their taint mark, so distillation still skips a marked one.
func TestMigration209MovesMechanicsOutOfRecallWithTheirMark(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, content_json, importance) VALUES
		 ('old-clean', 'episode_summary', 'Goal: The ride | Outcome: conversation', '{}', 8),
		 ('old-mail', 'episode_summary', 'Goal: triage | Outcome: success', '{}', 8),
		 ('tool', 'tool_event', 'bash: ok', '{}', 5);
		 INSERT INTO episodic_untrusted_source (episodic_id, source) VALUES ('old-mail', 'read_inbox');
		 INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions)
		 VALUES ('e1', 'episodic_memory', 'old-clean', 'x', x'00000000', 1);`); err != nil {
		t.Fatal(err)
	}
	sqlText, err := migrationsFS.ReadFile("migrations/209_episode_summaries.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, string(sqlText)); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM episodic_memory WHERE classification = 'episode_summary'`:                    0,
		`SELECT COUNT(*) FROM memory_fts WHERE content LIKE 'Goal:%'`:                                      0,
		`SELECT COUNT(*) FROM embeddings WHERE source_id = 'old-clean'`:                                    0,
		`SELECT COUNT(*) FROM episode_mechanics WHERE id = 'old-mail' AND untrusted_source = 'read_inbox'`: 1,
		`SELECT COUNT(*) FROM episode_mechanics WHERE id = 'old-clean' AND untrusted_source IS NULL`:       1,
		`SELECT COUNT(*) FROM episodic_memory WHERE id = 'tool'`:                                           1,
	} {
		var n int
		if err := store.QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("%s = %d, want %d", q, n, want)
		}
	}
}
