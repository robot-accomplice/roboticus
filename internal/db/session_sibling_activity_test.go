package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRecentSiblingActivity_SurfacesSameScopeAndIsolatesOtherPeers(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	nowMS := time.Now().UnixMilli()
	oldMS := time.Now().Add(-30 * time.Minute).UnixMilli()

	// Current active session, archived same-scope sibling (real-world rollover like e1b7af75 -> d433f613),
	// different-peer session, and internal agency session.
	for _, s := range []struct {
		id, scope, status string
		nonInt            int
	}{
		{"sess-cur", "telegram:op1", "active", 0},
		{"sess-sib", "telegram:op1", "archived", 0},
		{"sess-peer", "telegram:peer2", "active", 0},
		{"sess-agency", "agency:eval:1", "active", 0},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO sessions (id, agent_id, scope_key, status, non_interactive) VALUES (?, 'agent-1', ?, ?, ?)`,
			s.id, s.scope, s.status, s.nonInt); err != nil {
			t.Fatalf("insert session %s: %v", s.id, err)
		}
	}

	// Insert turns: running sibling, recent completed sibling, stale completed sibling, peer turn, agency turn.
	for _, tr := range []struct {
		id, sid, status, input string
		ts                     int64
	}{
		{"t-cur", "sess-cur", "running", "Current user prompt", nowMS},
		{"t-sib-run", "sess-sib", "running", "Reviewing surviving soul.md personality directives", nowMS},
		{"t-sib-done", "sess-sib", "completed", "Deployed PR #480", nowMS - 60_000},
		{"t-sib-old", "sess-sib", "completed", "Ancient turn from 30m ago", oldMS},
		{"t-peer", "sess-peer", "running", "Private peer message that must never leak", nowMS},
		{"t-agency", "sess-agency", "running", "Internal agency eval", nowMS},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO turns (id, session_id, status, channel, input_content, created_at) VALUES (?, ?, ?, 'api', ?, ?)`,
			tr.id, tr.sid, tr.status, tr.input, tr.ts); err != nil {
			t.Fatalf("insert turn %s: %v", tr.id, err)
		}
	}

	got, err := store.RecentSiblingActivity(ctx, "agent-1", "sess-cur", 5, 3)
	if err != nil {
		t.Fatalf("RecentSiblingActivity: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 sibling turns (running + recent completed), got %d: %+v", len(got), got)
	}
	if got[0].Status != "running" || got[1].Status != "completed" {
		t.Fatalf("expected running turn first, then recent completed; got %+v", got)
	}
	for _, item := range got {
		if item.SessionID != "sess-sib" {
			t.Fatalf("privacy leak: unexpected session %q in sibling activity", item.SessionID)
		}
	}

	// Disabled when windowMinutes <= 0.
	disabled, err := store.RecentSiblingActivity(ctx, "agent-1", "sess-cur", 0, 3)
	if err != nil {
		t.Fatalf("RecentSiblingActivity (disabled): %v", err)
	}
	if len(disabled) != 0 {
		t.Fatalf("window=0 must disable sibling activity, got %+v", disabled)
	}
}
