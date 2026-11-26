package db

import (
	"context"
	"testing"
	"time"
)

const migration198 = "198_delivery_times_epoch_ms.sql"

// TestMigration198_QueueTimesBecomeEpochMs pins the change that moves the five time columns of the
// delivery queue and the outbound write queue from TEXT to INTEGER epoch ms (KOP-434 phase 2).
//
// WHY THIS MATTERS: both queues decide "is this due" by comparing next_retry_at with now. While the
// column was TEXT, writers used two formats: the Go code wrote RFC3339 ("2026-01-02T03:04:05Z") and
// the defaults wrote "2026-01-02 03:04:05". As text, 'T' sorts after ' ', so an RFC3339 retry time
// compared with a datetime('now') cutoff read as LATER than now for the rest of its UTC day. Every
// value must come out as the same instant, whichever format wrote it.
//
// Each column fails toward its safe side when the text is unreadable:
//   - next_retry_at becomes the migration time, so the item is due now. A message retried once too
//     soon is better than a message that never sends.
//   - created_at becomes the migration time, so the row keeps a full retention window and still
//     shows in the dead-letter view.
func TestMigration198_QueueTimesBecomeEpochMs(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Put the three tables back in their pre-198 shape: every time column TEXT.
	for _, stmt := range []string{
		`DROP TABLE delivery_queue`,
		`DROP TABLE outbound_write_queue`,
		`DROP TABLE outbound_write_attempts`,
		`CREATE TABLE delivery_queue (
		    id TEXT PRIMARY KEY,
		    channel TEXT NOT NULL,
		    recipient_id TEXT NOT NULL,
		    content TEXT NOT NULL,
		    idempotency_key TEXT NOT NULL DEFAULT '',
		    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'in_flight', 'delivered', 'dead_letter')),
		    attempts INTEGER NOT NULL DEFAULT 0,
		    max_attempts INTEGER NOT NULL DEFAULT 5,
		    next_retry_at TEXT NOT NULL DEFAULT (datetime('now')),
		    last_error TEXT,
		    created_at TEXT NOT NULL DEFAULT (datetime('now')))`,
		`CREATE INDEX idx_delivery_queue_status ON delivery_queue(status, next_retry_at)`,
		`CREATE UNIQUE INDEX idx_delivery_queue_idem ON delivery_queue(idempotency_key) WHERE idempotency_key != ''`,
		`CREATE TABLE outbound_write_queue (
		    id TEXT PRIMARY KEY,
		    target TEXT NOT NULL,
		    payload TEXT NOT NULL,
		    idempotency_key TEXT NOT NULL DEFAULT '',
		    status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'in_flight', 'succeeded', 'dead_letter')),
		    attempts INTEGER NOT NULL DEFAULT 0,
		    max_attempts INTEGER NOT NULL DEFAULT 5,
		    next_retry_at TEXT NOT NULL DEFAULT (datetime('now')),
		    last_error TEXT,
		    created_at TEXT NOT NULL DEFAULT (datetime('now')))`,
		`CREATE INDEX idx_outbound_write_queue_status ON outbound_write_queue(status, next_retry_at)`,
		`CREATE UNIQUE INDEX idx_outbound_write_queue_idem ON outbound_write_queue(idempotency_key) WHERE idempotency_key != ''`,
		`CREATE TABLE outbound_write_attempts (
		    id TEXT PRIMARY KEY,
		    write_id TEXT NOT NULL,
		    attempt_no INTEGER NOT NULL,
		    outcome TEXT NOT NULL CHECK(outcome IN ('succeeded', 'failed')),
		    error TEXT NOT NULL DEFAULT '',
		    created_at TEXT NOT NULL DEFAULT (datetime('now')),
		    UNIQUE (write_id, attempt_no))`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	sqliteText, rfc := want.Format(dbTimeLayout), want.Format(time.RFC3339)
	seeds := map[string]string{"sqlite-text": sqliteText, "rfc3339-text": rfc, "unparseable": "x"}
	for id, ts := range seeds {
		for _, stmt := range []string{
			`INSERT INTO delivery_queue (id, channel, recipient_id, content, idempotency_key, status, next_retry_at, last_error, created_at)
			 VALUES (?, 'telegram', 'r1', 'hi', 'k-' || ?, 'pending', ?, 'e', ?)`,
			`INSERT INTO outbound_write_queue (id, target, payload, idempotency_key, status, next_retry_at, last_error, created_at)
			 VALUES (?, 'crm', '{}', 'k-' || ?, 'pending', ?, 'e', ?)`,
		} {
			if _, err := store.ExecContext(ctx, stmt, id, id, ts, ts); err != nil {
				t.Fatalf("seed %s: %v", id, err)
			}
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO outbound_write_attempts (id, write_id, attempt_no, outcome, error, created_at)
			 VALUES (?, ?, 1, 'failed', 'e', ?)`, "a-"+id, id, ts); err != nil {
			t.Fatalf("seed attempt %s: %v", id, err)
		}
	}

	sqlText, err := migrationsFS.ReadFile("migrations/" + migration198)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	before := EpochMs(time.Now())
	if err := store.applyMigration(migration198, 1_000_198, string(sqlText)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	after := EpochMs(time.Now())
	inMigrationWindow := func(ms int64) bool { return ms >= before && ms <= after }

	type times struct {
		types       string
		next, made  int64
		key, errMsg string
	}
	read := func(table, id string) (r times) {
		t.Helper()
		if err := store.QueryRowContext(ctx,
			`SELECT typeof(next_retry_at)||','||typeof(created_at), next_retry_at, created_at, idempotency_key, COALESCE(last_error, '')
			 FROM `+table+` WHERE id = ?`, id,
		).Scan(&r.types, &r.next, &r.made, &r.key, &r.errMsg); err != nil {
			t.Fatalf("%s %s: %v", table, id, err)
		}
		return
	}
	readAttempt := func(id string) (typ string, ms int64) {
		t.Helper()
		if err := store.QueryRowContext(ctx,
			`SELECT typeof(created_at), created_at FROM outbound_write_attempts WHERE write_id = ?`, id,
		).Scan(&typ, &ms); err != nil {
			t.Fatalf("attempt %s: %v", id, err)
		}
		return
	}
	w := EpochMs(want)
	for _, table := range []string{"delivery_queue", "outbound_write_queue"} {
		for _, id := range []string{"sqlite-text", "rfc3339-text"} {
			if r := read(table, id); r.types != "integer,integer" || r.next != w || r.made != w ||
				r.key != "k-"+id || r.errMsg != "e" {
				t.Errorf("%s %s: got %+v, want both times integer %d and other columns copied", table, id, r, w)
			}
		}
		bad := read(table, "unparseable")
		if bad.types != "integer,integer" || !inMigrationWindow(bad.next) {
			t.Errorf("%s unparseable next_retry_at = %+v: must be due now, never never", table, bad)
		}
		if !inMigrationWindow(bad.made) {
			t.Errorf("%s unparseable created_at = %+v: must keep a full retention window", table, bad)
		}
	}
	for _, id := range []string{"sqlite-text", "rfc3339-text"} {
		if typ, ms := readAttempt(id); typ != "integer" || ms != w {
			t.Errorf("attempt %s: created_at %s %d, want integer %d", id, typ, ms, w)
		}
	}
	if typ, ms := readAttempt("unparseable"); typ != "integer" || !inMigrationWindow(ms) {
		t.Errorf("attempt unparseable: created_at %s %d, want the migration time", typ, ms)
	}

	// The defaults must still fill the times, now as epoch ms.
	for _, stmt := range []string{
		`INSERT INTO delivery_queue (id, channel, recipient_id, content) VALUES ('fresh', 'telegram', 'r1', 'hi')`,
		`INSERT INTO outbound_write_queue (id, target, payload) VALUES ('fresh', 'crm', '{}')`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"delivery_queue", "outbound_write_queue"} {
		if r := read(table, "fresh"); r.types != "integer,integer" || r.next < before || r.made < before {
			t.Errorf("%s fresh: got %+v, want integer defaults >= %d", table, r, before)
		}
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO outbound_write_attempts (id, write_id, attempt_no, outcome) VALUES ('a-fresh', 'fresh', 1, 'failed')`); err != nil {
		t.Fatal(err)
	}
	if typ, ms := readAttempt("fresh"); typ != "integer" || ms < before {
		t.Errorf("attempt fresh: created_at %s %d, want integer default >= %d", typ, ms, before)
	}

	// The rebuilt tables must keep their constraints: the idempotency key stays unique, the
	// status CHECK still refuses an unknown status, and one attempt number is one row.
	for _, stmt := range []string{
		`INSERT INTO delivery_queue (id, channel, recipient_id, content, idempotency_key) VALUES ('dup', 'telegram', 'r1', 'hi', 'k-sqlite-text')`,
		`INSERT INTO outbound_write_queue (id, target, payload, idempotency_key) VALUES ('dup', 'crm', '{}', 'k-sqlite-text')`,
		`INSERT INTO delivery_queue (id, channel, recipient_id, content, status) VALUES ('bad-status', 'telegram', 'r1', 'hi', 'lost')`,
		`INSERT INTO outbound_write_queue (id, target, payload, status) VALUES ('bad-status', 'crm', '{}', 'lost')`,
		`INSERT INTO outbound_write_attempts (id, write_id, attempt_no, outcome) VALUES ('a-dup', 'fresh', 1, 'failed')`,
	} {
		if _, err := store.ExecContext(ctx, stmt); err == nil {
			t.Errorf("constraint lost: accepted %s", stmt)
		}
	}
	for _, name := range []string{
		"idx_delivery_queue_status", "idx_delivery_queue_idem",
		"idx_outbound_write_queue_status", "idx_outbound_write_queue_idem",
	} {
		var n int
		if err := store.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name,
		).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s missing after migration (count %d, err %v)", name, n, err)
		}
	}

	// The RFC3339 row is the one the text comparison hid until the next UTC day. After the change
	// the claim must see every due row, whichever format wrote it.
	claimed, err := NewOutboundWriteRepository(store).ClaimDue(ctx, time.Now().Add(time.Millisecond), 10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range claimed {
		got[c.ID] = true
	}
	for _, id := range []string{"sqlite-text", "rfc3339-text", "unparseable", "fresh"} {
		if !got[id] {
			t.Errorf("ClaimDue after migration missed due write %q (claimed %v)", id, got)
		}
	}
}
