package db

import (
	"context"
	"testing"
	"time"
)

const migration195 = "195_consent_created_at_epoch_ms.sql"

// TestMigration195_ConsentCreatedAtBecomesEpochMs pins the rebuild that moves
// consent_requests.created_at from TEXT to INTEGER epoch ms (KOP-434 phase 2).
//
// WHY THIS MATTERS: created_at is the column the retention prune ages consent records by.
// Every existing row must keep its real age: a row that lost its time would either be kept
// past its window or deleted early. A value that does not parse takes the migration time,
// so the row stays for a full window instead of being deleted on the next sweep. New rows
// must still get a time without the writer binding one, because consent.go relies on the
// column default.
func TestMigration195_ConsentCreatedAtBecomesEpochMs(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Put the table back in its post-194 shape: created_at TEXT, the other two INTEGER.
	for _, stmt := range []string{
		`DROP TABLE consent_requests`,
		`CREATE TABLE consent_requests (
		    id TEXT PRIMARY KEY,
		    session_id TEXT NOT NULL REFERENCES sessions(id),
		    origin_channel TEXT NOT NULL DEFAULT '',
		    origin_recipient TEXT NOT NULL DEFAULT '',
		    requesting_channel TEXT NOT NULL DEFAULT '',
		    requesting_recipient TEXT NOT NULL DEFAULT '',
		    consent_type TEXT NOT NULL DEFAULT 'cross_channel',
		    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'fulfilled', 'granted', 'denied')),
		    granted_by TEXT,
		    created_at TEXT NOT NULL DEFAULT (datetime('now')),
		    expires_at INTEGER,
		    resolved_at INTEGER)`,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a', 'k')`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for id, created := range map[string]string{
		"sqlite-text":  want.Format(dbTimeLayout),
		"rfc3339-text": want.Format(time.RFC3339),
		"unparseable":  "not a time",
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO consent_requests (id, session_id, created_at, expires_at) VALUES (?, 's1', ?, 42)`,
			id, created); err != nil {
			t.Fatal(err)
		}
	}

	sqlText, err := migrationsFS.ReadFile("migrations/" + migration195)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	before := EpochMs(time.Now())
	if err := store.applyMigration(migration195, 1_000_195, string(sqlText)); err != nil {
		t.Fatalf("apply: %v", err)
	}

	read := func(id string) (typ string, ms, expires int64) {
		t.Helper()
		if err := store.QueryRowContext(ctx,
			`SELECT typeof(created_at), created_at, COALESCE(expires_at, 0) FROM consent_requests WHERE id = ?`, id,
		).Scan(&typ, &ms, &expires); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return
	}
	for _, id := range []string{"sqlite-text", "rfc3339-text"} {
		typ, ms, expires := read(id)
		if typ != "integer" || ms != EpochMs(want) {
			t.Errorf("%s: created_at = %s %d, want integer %d", id, typ, ms, EpochMs(want))
		}
		if expires != 42 {
			t.Errorf("%s: expires_at = %d, want 42 (other columns must copy unchanged)", id, expires)
		}
	}
	if typ, ms, _ := read("unparseable"); typ != "integer" || ms < before {
		t.Errorf("unparseable: created_at = %s %d, want integer >= migration time %d", typ, ms, before)
	}

	// The default must still fill created_at, now as epoch ms.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO consent_requests (id, session_id) VALUES ('fresh', 's1')`); err != nil {
		t.Fatal(err)
	}
	if typ, ms, _ := read("fresh"); typ != "integer" || ms < before {
		t.Errorf("fresh: created_at = %s %d, want integer default >= %d", typ, ms, before)
	}

	var idx int
	if err := store.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_consent_requests_session'`,
	).Scan(&idx); err != nil || idx != 1 {
		t.Errorf("idx_consent_requests_session missing after rebuild (count %d, err %v)", idx, err)
	}
}
