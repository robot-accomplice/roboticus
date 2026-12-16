package db

import (
	"strings"
	"testing"
)

// A fresh install creates the baseline DDL (embeddedSchemaVersion) and then runs every migration
// above it, so migration 212 is the only source of source_extraction_log and of
// memory_review_queue.notified_at. A fresh store must carry every column the code writes, or
// curation fails on a new install while upgraded stores work.
func TestFreshStore_HasTheSourceExtractionSchema(t *testing.T) {
	if embeddedSchemaVersion >= 212 {
		t.Fatalf("the baseline (version %d) now folds migration 212: this test must read the baseline DDL instead", embeddedSchemaVersion)
	}
	store := testStore(t)
	for table, want := range map[string][]string{
		"source_extraction_log": {"tool_call_id", "chunk", "session_id", "tool_name", "chunk_sha", "chunks", "status",
			"attempts", "strict_parse", "facts_written", "duplicate_of", "model", "request", "response", "error",
			"duration_ms", "updated_at"},
		"memory_review_queue": {"notified_at"},
	} {
		for _, col := range want {
			ok, err := store.columnExists(table, col)
			if err != nil {
				t.Fatalf("%s.%s: %v", table, col, err)
			}
			if !ok {
				t.Errorf("a fresh store has no %s.%s", table, col)
			}
		}
	}
	var applied int
	if err := store.writeDB.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version = 212").Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("migration 212 recorded %d times on a fresh store (err %v), want 1", applied, err)
	}
	var idx string
	if err := store.writeDB.QueryRow(`SELECT group_concat(name, ',') FROM sqlite_master WHERE type = 'index' AND tbl_name = 'source_extraction_log'`).Scan(&idx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(idx, "session") {
		t.Errorf("source_extraction_log has no session index (indexes: %s): the session delete scans the table", idx)
	}
}
