package db

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// TestRepairExpiredSessions pins #1 AND the release-premortem blocker fix: expiry is keyed on
// REAL last activity (turns/messages), not sessions.updated_at (which is frozen at creation). So
// a dormant old session is expired, but an old session with a RECENT turn (an actively-used long
// conversation) and a brand-new session are NOT — and a terminal session is untouched. Also
// exercises the chunk loop across a >1-chunk backlog.
func TestRepairExpiredSessions(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -30).Format("2006-01-02 15:04:05")
	recent := now.Format("2006-01-02 15:04:05")

	insSession := func(id, status, created string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
			id, "duncan", id, status, created, created); err != nil {
			t.Fatal(err)
		}
	}
	insTurn := func(id, sessionID, created string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO turns (id, session_id, created_at) VALUES (?,?,?)`, id, sessionID, created); err != nil {
			t.Fatal(err)
		}
	}

	// Dormant old sessions (no activity) across >1 chunk — all must expire.
	for i := 0; i < sessionExpiryChunkSize+5; i++ {
		insSession("dormant-"+strconv.Itoa(i), "active", old)
	}
	// Old session created before the window BUT with a recent turn → actively used → MUST be kept.
	// (An updated_at-keyed predicate would wrongly expire this — the blocker.)
	insSession("old-but-active", "active", old)
	insTurn("t-active", "old-but-active", recent)
	// Brand-new empty session → not stale → kept.
	insSession("new-empty", "active", recent)
	// Already-terminal → untouched.
	insSession("old-archived", "archived", old)

	n, err := store.repairExpiredSessions(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(sessionExpiryChunkSize+5) {
		t.Fatalf("expected exactly the %d dormant sessions expired, got %d", sessionExpiryChunkSize+5, n)
	}
	status := func(id string) string {
		var s string
		_ = store.QueryRowContext(ctx, `SELECT status FROM sessions WHERE id=?`, id).Scan(&s)
		return s
	}
	if status("old-but-active") != "active" {
		t.Error("an old session with a RECENT turn must NOT be expired (live-conversation blocker)")
	}
	if status("new-empty") != "active" {
		t.Error("a brand-new session must NOT be expired")
	}
	if status("old-archived") != "archived" {
		t.Error("already-terminal session must be untouched")
	}
	if status("dormant-0") != "expired" {
		t.Error("a dormant old session must be expired")
	}
}
