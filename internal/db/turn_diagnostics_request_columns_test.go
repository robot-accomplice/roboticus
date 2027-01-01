package db

import (
	"context"
	"testing"
)

// TestEnsureOptionalColumns_AddsRequestSizingColumnsToALegacyTable proves an EXISTING production
// database gains the three request-sizing columns on open.
//
// This is a prod-safety test, not a schema formality. ensureOptionalColumns treats a failed ALTER as a
// hard error that aborts Open, so a column type SQLite refuses to add to a populated table would stop
// the daemon from starting against ~/.roboticus rather than degrade quietly. Two of these are
// "INTEGER NOT NULL DEFAULT 0" -- legal in ALTER TABLE ADD COLUMN only BECAUSE they carry a default,
// which is exactly the kind of assumption that should be executed rather than reasoned about.
func TestEnsureOptionalColumns_AddsRequestSizingColumnsToALegacyTable(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	// Recreate turn_diagnostics as it existed before the request-sizing columns, and give it a row:
	// ALTER on an EMPTY table can succeed where a populated one fails, so an empty table would be a
	// weaker test than the situation this protects.
	if _, err := store.ExecContext(ctx, `ALTER TABLE turn_diagnostics RENAME TO turn_diagnostics_legacy`); err != nil {
		t.Fatalf("rename turn_diagnostics: %v", err)
	}
	if _, err := store.ExecContext(ctx, `
CREATE TABLE turn_diagnostics (
    id TEXT PRIMARY KEY,
    turn_id TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    channel TEXT NOT NULL DEFAULT 'api',
    status TEXT NOT NULL DEFAULT 'ok',
    request_messages INTEGER NOT NULL DEFAULT 0,
    request_tools INTEGER NOT NULL DEFAULT 0,
    request_approx_tokens INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
)`); err != nil {
		t.Fatalf("create legacy turn_diagnostics: %v", err)
	}
	if _, err := store.ExecContext(ctx, `DROP TABLE turn_diagnostics_legacy`); err != nil {
		t.Fatalf("drop original turn_diagnostics: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO turn_diagnostics (id, turn_id) VALUES ('d1', 'turn-legacy')`); err != nil {
		t.Fatalf("seed a pre-existing row: %v", err)
	}

	if err := store.ensureOptionalColumns(); err != nil {
		t.Fatalf("ensureOptionalColumns failed on a populated legacy table; the daemon would refuse to open an existing state.db: %v", err)
	}

	for _, col := range []string{"request_tool_schema_tokens", "request_assembled_tokens", "request_tool_schemas_json"} {
		exists, err := store.columnExists("turn_diagnostics", col)
		if err != nil {
			t.Fatalf("columnExists(%s): %v", col, err)
		}
		if !exists {
			t.Errorf("column %s was not added; the diagnostics write would fail with 'no such column' on every turn", col)
		}
	}

	// The pre-existing row must still be readable, with the integer columns defaulted rather than NULL
	// -- the read query scans them into ints without COALESCE, so a NULL would be a scan error.
	var schemaTokens, assembledTokens int
	if err := store.QueryRowContext(ctx,
		`SELECT request_tool_schema_tokens, request_assembled_tokens FROM turn_diagnostics WHERE turn_id = ?`,
		"turn-legacy").Scan(&schemaTokens, &assembledTokens); err != nil {
		t.Fatalf("read the backfilled row: %v", err)
	}
	if schemaTokens != 0 || assembledTokens != 0 {
		t.Errorf("backfilled row = (%d, %d), want (0, 0)", schemaTokens, assembledTokens)
	}
}
