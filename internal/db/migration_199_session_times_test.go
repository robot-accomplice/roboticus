package db

import (
	"context"
	"testing"
	"time"
)

const migration199 = "199_session_times_epoch_ms.sql"

// TestMigration199_SessionTimesBecomeEpochMs pins the change that moves the session time columns
// (sessions.created_at/updated_at, turns.created_at, session_messages.created_at) from TEXT to
// INTEGER epoch ms (KOP-434 phase 2).
//
// WHY THIS MATTERS:
//   - sessions and turns are foreign-key parents. A table rebuild would DROP them, and the
//     implicit delete would cascade into, or block on, every child. The migration must keep
//     every child row.
//   - An unreadable time must become the migration time: the session reads as new and active,
//     so the idle sweep and retention do not remove it early.
//   - An insert that omits a time must still get the current epoch ms, as the old default gave.
//   - session_messages must keep insert order, because messages in the same second sort by it.
func TestMigration199_SessionTimesBecomeEpochMs(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := store.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	// Put the four columns back in their pre-199 shape: declared TEXT. sessions and turns get
	// a reverse column swap for the same FK reason the migration has; session_messages is rebuilt.
	for _, stmt := range []string{
		`DROP TRIGGER sessions_time_default`,
		`DROP TRIGGER turns_time_default`,
		`DROP INDEX idx_sessions_status_updated`,
		`DROP INDEX idx_turns_session`,
		`DROP INDEX idx_session_messages_session`,
		`ALTER TABLE sessions DROP COLUMN created_at`,
		`ALTER TABLE sessions DROP COLUMN updated_at`,
		`ALTER TABLE sessions ADD COLUMN created_at TEXT`,
		`ALTER TABLE sessions ADD COLUMN updated_at TEXT`,
		`ALTER TABLE turns DROP COLUMN created_at`,
		`ALTER TABLE turns ADD COLUMN created_at TEXT`,
		`DROP TABLE session_messages`,
		`CREATE TABLE session_messages (
		    id TEXT PRIMARY KEY,
		    session_id TEXT NOT NULL REFERENCES sessions(id),
		    parent_id TEXT,
		    role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system', 'tool')),
		    content TEXT NOT NULL,
		    usage_json TEXT,
		    topic_tag TEXT,
		    created_at TEXT NOT NULL DEFAULT (datetime('now')),
		    content_parts_json TEXT)`,
	} {
		exec(stmt)
	}

	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	w := EpochMs(want)
	sqliteText, rfc := want.Format(dbTimeLayout), want.Format(time.RFC3339)
	forms := map[string]string{"sqlite-text": sqliteText, "rfc3339-text": rfc, "unparseable": "x"}
	for id, ts := range forms {
		exec(`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at) VALUES (?, 'a1', ?, 'archived', ?, ?)`,
			id, "scope-"+id, ts, ts)
		exec(`INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, ?)`, "turn-"+id, id, ts)
		exec(`INSERT INTO tool_calls (id, turn_id, tool_name, input, status) VALUES (?, ?, 't', '{}', 'ok')`,
			"call-"+id, "turn-"+id)
	}
	// Three messages in the same second: only rowid order tells them apart.
	for _, id := range []string{"m3", "m1", "m2"} {
		exec(`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, 'sqlite-text', 'user', ?, ?)`,
			id, "body-"+id, sqliteText)
	}
	exec(`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES ('m-bad', 'unparseable', 'user', 'b', 'x')`)

	sqlText, err := migrationsFS.ReadFile("migrations/" + migration199)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	before := EpochMs(time.Now())
	if err := store.applyMigration(migration199, 1_000_199, string(sqlText)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	after := EpochMs(time.Now())
	inMigrationWindow := func(ms int64) bool { return ms >= before && ms <= after }

	readTime := func(query, id string) (typ string, ms int64) {
		t.Helper()
		if err := store.QueryRowContext(ctx, query, id).Scan(&typ, &ms); err != nil {
			t.Fatalf("%s [%s]: %v", query, id, err)
		}
		return
	}
	columns := []string{
		`SELECT typeof(created_at), created_at FROM sessions WHERE id = ?`,
		`SELECT typeof(updated_at), updated_at FROM sessions WHERE id = ?`,
		`SELECT typeof(created_at), created_at FROM turns WHERE id = 'turn-' || ?`,
	}
	for id := range forms {
		for _, q := range columns {
			typ, ms := readTime(q, id)
			switch {
			case typ != "integer":
				t.Errorf("%s [%s]: typeof %s, want integer", q, id, typ)
			case id == "unparseable" && !inMigrationWindow(ms):
				t.Errorf("%s [%s]: %d, want the migration time so the row is not swept early", q, id, ms)
			case id != "unparseable" && ms != w:
				t.Errorf("%s [%s]: %d, want %d", q, id, ms, w)
			}
		}
	}
	if typ, ms := readTime(`SELECT typeof(created_at), created_at FROM session_messages WHERE id = ?`, "m1"); typ != "integer" || ms != w {
		t.Errorf("m1: %s %d, want integer %d", typ, ms, w)
	}
	if typ, ms := readTime(`SELECT typeof(created_at), created_at FROM session_messages WHERE id = ?`, "m-bad"); typ != "integer" || !inMigrationWindow(ms) {
		t.Errorf("m-bad: %s %d, want the migration time", typ, ms)
	}

	// No child row may be lost to the parent column swap.
	for table, wantN := range map[string]int{"turns": 3, "tool_calls": 3, "session_messages": 4} {
		var n int
		if err := store.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil || n != wantN {
			t.Errorf("%s: %d rows (err %v), want %d kept", table, n, err, wantN)
		}
	}

	// Same-second messages keep insert order.
	rows, err := store.QueryContext(ctx,
		`SELECT id FROM session_messages WHERE session_id = 'sqlite-text' ORDER BY created_at, rowid`)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		order = append(order, id)
	}
	_ = rows.Close()
	if got := len(order); got != 3 || order[0] != "m3" || order[1] != "m1" || order[2] != "m2" {
		t.Errorf("message order %v, want [m3 m1 m2] (insert order)", order)
	}

	// The declared type is INTEGER on every column.
	for table, col := range map[string][]string{"sessions": {"created_at", "updated_at"}, "turns": {"created_at"}, "session_messages": {"created_at"}} {
		for _, c := range col {
			var typ string
			if err := store.QueryRowContext(ctx,
				`SELECT type FROM pragma_table_info(?) WHERE name = ?`, table, c).Scan(&typ); err != nil || typ != "INTEGER" {
				t.Errorf("%s.%s declared %q (err %v), want INTEGER", table, c, typ, err)
			}
		}
	}

	// An insert that omits the time still gets the current epoch ms.
	exec(`INSERT INTO sessions (id, agent_id, scope_key) VALUES ('fresh', 'a1', 'scope-fresh')`)
	exec(`INSERT INTO turns (id, session_id) VALUES ('turn-fresh', 'fresh')`)
	exec(`INSERT INTO session_messages (id, session_id, role, content) VALUES ('m-fresh', 'fresh', 'user', 'hi')`)
	for _, c := range []struct{ q, id string }{
		{columns[0], "fresh"}, {columns[1], "fresh"}, {columns[2], "fresh"},
		{`SELECT typeof(created_at), created_at FROM session_messages WHERE id = ?`, "m-fresh"},
	} {
		if typ, ms := readTime(c.q, c.id); typ != "integer" || ms < before {
			t.Errorf("%s [%s]: %s %d, want integer default >= %d", c.q, c.id, typ, ms, before)
		}
	}

	// The foreign keys still hold.
	for _, stmt := range []string{
		`INSERT INTO turns (id, session_id) VALUES ('orphan-turn', 'no-such-session')`,
		`INSERT INTO session_messages (id, session_id, role, content) VALUES ('orphan-msg', 'no-such-session', 'user', 'x')`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err == nil {
			t.Errorf("accepted an orphan row: the foreign key is lost: %s", stmt)
		}
	}

	for _, name := range []string{"idx_sessions_status_updated", "idx_turns_session", "idx_session_messages_session"} {
		var n int
		if err := store.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name,
		).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s missing after migration (count %d, err %v)", name, n, err)
		}
	}
}
