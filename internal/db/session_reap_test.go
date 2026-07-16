package db

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"roboticus/internal/core"
)

// insReapSession/insReapTurn/insReapMessage mirror the fixtures in expired_sessions_test.go.
func insReapSession(t *testing.T, store *Store, id, status, created string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
		id, "duncan", id, status, created, created); err != nil {
		t.Fatal(err)
	}
}

func insReapTurn(t *testing.T, store *Store, id, sessionID, created string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turns (id, session_id, created_at) VALUES (?,?,?)`, id, sessionID, created); err != nil {
		t.Fatal(err)
	}
}

func sessionExists(t *testing.T, store *Store, id string) bool {
	t.Helper()
	var n int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM sessions WHERE id=?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// TestRepairAgedExpiredSessions_ReapsDormantAndSparesActive pins the reap that gives the
// session cascade its missing age trigger.
//
// WHY this matters: deleteSessionCascade always worked, but nothing ever invoked it by age --
// repairExpiredSessions only MARKS a session 'expired'. So the sessions/turns/session_messages/
// tool_calls family grew forever on any long-lived instance while the retention registry
// claimed those tables were "pruned by age". That is the unbounded-growth vector behind the
// 2026-06-26 1.29GB startup stall.
//
// The spare-cases are the load-bearing half: this DELETES the user's conversation history, so a
// reap keyed on creation alone would destroy a long-running conversation that was active last
// week the instant it expired. Dormancy across the WHOLE window is the only safe basis.
func TestRepairAgedExpiredSessions_ReapsDormantAndSparesActive(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	ancient := now.AddDate(0, 0, -200).Format("2006-01-02 15:04:05")
	recent := now.Format("2006-01-02 15:04:05")

	// Dormant, expired, created long before the window → REAP (with its turn).
	insReapSession(t, store, "dormant-expired", "expired", ancient)
	insReapTurn(t, store, "t-dormant", "dormant-expired", ancient)

	// Expired and ANCIENT, but has a RECENT turn: a long conversation someone came back to.
	// Reaping on created_at alone would delete it. MUST be spared.
	insReapSession(t, store, "old-but-recently-active", "expired", ancient)
	insReapTurn(t, store, "t-recent", "old-but-recently-active", recent)

	// Expired but created INSIDE the window → too young to reap.
	insReapSession(t, store, "young-expired", "expired", recent)

	// Ancient and dormant but still ACTIVE (never expired) → not a reap candidate; the expiry
	// pass owns that transition, and the reap must not front-run it.
	insReapSession(t, store, "ancient-active", "active", ancient)

	n, err := store.repairAgedExpiredSessions(ctx, core.DefaultSessionRetentionDays, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected exactly the 1 dormant expired session reaped, got %d", n)
	}

	if sessionExists(t, store, "dormant-expired") {
		t.Error("a dormant expired session past the window must be reaped")
	}
	for _, id := range []string{"old-but-recently-active", "young-expired", "ancient-active"} {
		if !sessionExists(t, store, id) {
			t.Errorf("%s must be spared: reaping it destroys conversation history", id)
		}
	}

	// The cascade must actually reclaim the children — reaping the parent alone would
	// orphan rows and reclaim none of the bytes that caused the stall.
	var turns int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM turns WHERE session_id='dormant-expired'`).Scan(&turns); err != nil {
		t.Fatal(err)
	}
	if turns != 0 {
		t.Errorf("reap must cascade to the session's turns, %d survived", turns)
	}
	// The spared session keeps its turn.
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM turns WHERE session_id='old-but-recently-active'`).Scan(&turns); err != nil {
		t.Fatal(err)
	}
	if turns != 1 {
		t.Errorf("a spared session must keep its turns, got %d", turns)
	}
}

// TestRepairAgedExpiredSessions_RetentionFloor pins the fail-safe: this reap deletes the USER's
// data, so a misconfigured tiny or zero window must degrade to SessionRetentionMinDays rather
// than wipe conversation history. An operator wanting a shorter lifetime deletes explicitly;
// hygiene must never become that instrument by misconfiguration.
func TestRepairAgedExpiredSessions_RetentionFloor(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// Dormant for 10 days: inside the 30-day floor, so an operator's "1" must not reap it.
	tenDaysAgo := now.AddDate(0, 0, -10).Format("2006-01-02 15:04:05")
	insReapSession(t, store, "recent-dormant", "expired", tenDaysAgo)

	n, err := store.repairAgedExpiredSessions(ctx, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a 1-day window must be floored to %d days, but %d session(s) were reaped",
			core.SessionRetentionMinDays, n)
	}
	if !sessionExists(t, store, "recent-dormant") {
		t.Fatal("retention floor must protect a session dormant less than the floor")
	}

	// 0 = auto must resolve to the default window, not to "reap everything".
	if n, err = store.repairAgedExpiredSessions(ctx, 0, now); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("0 must mean the %d-day default, not an unbounded reap (%d reaped)",
			core.DefaultSessionRetentionDays, n)
	}
}

// TestSessionCascade_CoversEverySessionForeignKey is a structural guard against
// "recurring-source #1": a session-scoped dependent added later, carrying a sessions(id) FK
// with no ON DELETE CASCADE and no entry in deleteSessionCascade.
//
// WHY structural rather than one test per table: session_digests was exactly this bug and it
// shipped. Under foreign_keys=ON its FK made DELETE FROM sessions fail with error 787, which
// broke BOTH the age reaper and the user's own "delete this conversation" — a data-loss-adjacent
// failure that no amount of per-table testing would have predicted, because the defect is
// introduced by the NEXT table someone adds. This asks SQLite for the real FK graph, so a new
// dependent fails here the day it is created rather than the day a reap hits it in production.
func TestSessionCascade_CoversEverySessionForeignKey(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	rows, err := store.QueryContext(ctx,
		`SELECT m.name FROM sqlite_master m
		  WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%'
		  ORDER BY m.name`)
	if err != nil {
		t.Fatalf("enumerate tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	_ = rows.Close()

	// working_memory is the one deliberate exclusion: its session_id is provenance, not
	// ownership, so the agent's executive state outlives the session (repairAgencyChurnArtifacts
	// owns its lifecycle). It carries no sessions(id) FK, so it cannot block a delete.
	var blocking []string
	for _, tbl := range tables {
		fks, err := store.QueryContext(ctx, `SELECT "table", on_delete FROM pragma_foreign_key_list(?)`, tbl)
		if err != nil {
			t.Fatalf("fk list for %s: %v", tbl, err)
		}
		for fks.Next() {
			var parent, onDelete string
			if err := fks.Scan(&parent, &onDelete); err != nil {
				t.Fatal(err)
			}
			if parent != "sessions" || onDelete == "CASCADE" {
				continue // SQLite reclaims it for us
			}
			// A hard FK to sessions: deleteSessionCascade MUST delete it first or the
			// parent delete fails under foreign_keys=ON.
			if !cascadeDeletes(t, store, tbl) {
				blocking = append(blocking, tbl)
			}
		}
		_ = fks.Close()
	}

	if len(blocking) > 0 {
		t.Errorf("these tables hold a sessions(id) FK with no ON DELETE CASCADE and are NOT deleted by "+
			"deleteSessionCascade, so a session carrying one of their rows cannot be deleted at all "+
			"(FK error 787) — breaking both the age reaper and user-initiated delete.\n"+
			"Add each to deleteSessionCascade (repository.go), children-first:\n  %v", blocking)
	}
}

// cascadeDeletes reports whether deleteSessionCascade actually removes tbl's rows, proven by
// running it rather than by grepping source: a real session with a real child row must leave
// zero rows behind. Behaviour, not a declaration that can drift out of date.
func cascadeDeletes(t *testing.T, store *Store, tbl string) bool {
	t.Helper()
	ctx := context.Background()
	sid := "cascade-probe-" + tbl
	tid := "cascade-probe-turn-" + tbl
	insReapSession(t, store, sid, "expired", "2020-01-01 00:00:00")
	insReapTurn(t, store, tid, sid, "2020-01-01 00:00:00")

	parents := map[string]string{"session_id": sid, "turn_id": tid}
	if err := insertProbeRow(ctx, store, tbl, "probe-"+tbl, "2020-01-01 00:00:00", parents); err != nil {
		t.Fatalf("insert probe row into %s: %v", tbl, err)
	}
	if err := store.InTx(ctx, func(tx *sql.Tx) error {
		return deleteSessionCascade(ctx, tx, sid)
	}); err != nil {
		return false // the cascade could not even complete: definitionally not covered
	}
	var n int
	if err := store.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM "+tbl+" WHERE session_id = ?", sid).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", tbl, err)
	}
	return n == 0
}

// TestListSessions_OrdersByRealActivityNotArchiveTime pins the recency fix.
//
// ListSessions ordered by updated_at, which is bumped ONLY on archive -- never per turn or
// message. So the list ranked the most recently ARCHIVED session first, while a conversation
// someone used minutes ago sat wherever its creation date put it. That is the same trap the
// session-expiry predicate documents and the H1 reap had to avoid: updated_at is not recency.
func TestListSessions_OrdersByRealActivityNotArchiveTime(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -60).Format("2006-01-02 15:04:05")
	recent := now.Format("2006-01-02 15:04:05")

	// Created long ago, but USED just now: must rank first.
	insReapSession(t, store, "old-but-active", "active", old)
	insReapTurn(t, store, "t-recent", "old-but-active", recent)

	// Created long ago and ARCHIVED just now, so its updated_at is the newest value in the
	// table. Under the old ordering this jumped to the top purely for being archived.
	insReapSession(t, store, "just-archived", "active", old)
	if _, err := store.ExecContext(ctx,
		`UPDATE sessions SET status='archived', updated_at=? WHERE id='just-archived'`, recent); err != nil {
		t.Fatal(err)
	}

	sessions, err := store.ListSessions(ctx, "duncan", 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(sessions) < 2 {
		t.Fatalf("expected both sessions, got %d", len(sessions))
	}
	if sessions[0].ID != "old-but-active" {
		t.Errorf("the session with REAL recent activity must rank first; got %q "+
			"(ordering by archive time is not recency)", sessions[0].ID)
	}
}
