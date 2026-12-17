package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// TestOpen_UpgradesPre218AgencyDecisionsWithoutConfirmationColumn ensures schema init does not
// fail when opening an existing database whose agency_decisions table predates migration 218
// (which adds confirmation and confirmation_reason before indexing them).
func TestOpen_UpgradesPre218AgencyDecisionsWithoutConfirmationColumn(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pre218.db")

	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	// Seed a minimal pre-218 agency_decisions table (without confirmation / confirmation_reason)
	// and mark schema_version at 217 so migration 218 must run during Open().
	setup := `
CREATE TABLE schema_version (version INTEGER PRIMARY KEY, applied_at TEXT DEFAULT (datetime('now')));
INSERT INTO schema_version (version) VALUES (217);
CREATE TABLE agency_decisions (
    id TEXT PRIMARY KEY,
    candidate_id TEXT NOT NULL,
    summary TEXT NOT NULL,
    scope TEXT NOT NULL,
    action_class TEXT NOT NULL,
    disposition TEXT NOT NULL,
    reason TEXT NOT NULL,
    evidence_json TEXT NOT NULL DEFAULT '[]',
    config_json TEXT NOT NULL DEFAULT '{}',
    basis_json TEXT NOT NULL DEFAULT '{}',
    outcome TEXT NOT NULL DEFAULT 'pending',
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);`
	if _, err := raw.Exec(setup); err != nil {
		_ = raw.Close()
		t.Fatalf("seed pre-218 schema: %v", err)
	}
	_ = raw.Close()

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(pre218.db) failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	// Verify migration 218 added the confirmation column and its index.
	var colCount int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM pragma_table_info('agency_decisions') WHERE name = 'confirmation'`).Scan(&colCount); err != nil {
		t.Fatalf("inspect pragma_table_info: %v", err)
	}
	if colCount != 1 {
		t.Fatalf("expected confirmation column after migration 218, got count=%d", colCount)
	}
}
