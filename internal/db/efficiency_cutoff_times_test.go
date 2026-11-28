// KOP-434: sessions.created_at holds INTEGER epoch ms since migration 199, but cutoffExpr
// yields a TEXT datetime. SQLite orders by storage class before value and every INTEGER sorts
// before every TEXT, so "epoch_ms >= '2026-11-27 ...'" is false for every row. The window
// queries over sessions silently counted zero, which reads as "no activity" rather than an error.
package db

import (
	"context"
	"testing"
)

func TestBuildUserProfile_CountsSessionsInsideTheWindow(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	sessions := NewSessionRepository(store)
	if err := sessions.CreateSession(ctx, "sess-cutoff-1", "agent-1", "scope-1"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	repo := NewEfficiencyRepository(store)
	profile, err := repo.BuildUserProfile(ctx, "24h")
	if err != nil {
		t.Fatalf("BuildUserProfile: %v", err)
	}
	// The session was created moments ago, so a 24h window must see it.
	if profile.TotalSessions != 1 {
		t.Fatalf("BuildUserProfile(24h) TotalSessions = %d, want 1; a session created now must fall inside the window", profile.TotalSessions)
	}
}
