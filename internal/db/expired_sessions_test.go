package db

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// TestRepairExpiredSessions pins #1: a stale 'active' session past the TTL is expired, while a
// recently-active session and an already-terminal (archived) session are left alone. Also checks
// the chunked loop drains a backlog larger than one chunk.
func TestRepairExpiredSessions(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -30).Format("2006-01-02 15:04:05")
	recent := now.Format("2006-01-02 15:04:05")

	ins := func(id, status, updated string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO sessions (id, agent_id, scope_key, status, updated_at) VALUES (?,?,?,?,?)`,
			id, "duncan", id, status, updated); err != nil {
			t.Fatal(err)
		}
	}
	// A backlog larger than one chunk to exercise the loop.
	for i := 0; i < sessionExpiryChunkSize+5; i++ {
		ins("old-active-"+strconv.Itoa(i), "active", old)
	}
	ins("recent-active", "active", recent)
	ins("old-archived", "archived", old)

	n, err := store.repairExpiredSessions(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(sessionExpiryChunkSize+5) {
		t.Fatalf("expected %d stale active sessions expired, got %d", sessionExpiryChunkSize+5, n)
	}
	status := func(id string) string {
		var s string
		_ = store.QueryRowContext(ctx, `SELECT status FROM sessions WHERE id=?`, id).Scan(&s)
		return s
	}
	if status("recent-active") != "active" {
		t.Error("recent active session must NOT be expired")
	}
	if status("old-archived") != "archived" {
		t.Error("already-terminal session must be untouched")
	}
	if status("old-active-0") != "expired" {
		t.Error("stale active session must be expired")
	}
}
