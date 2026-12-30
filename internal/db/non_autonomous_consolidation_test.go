package db

import (
	"context"
	"testing"
	"time"
)

func TestPendingFactUnitsAndEpisodes_ExcludeAutonomousSessions(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()
	now := time.Now().UTC().UnixMilli()

	// Insert an agency session, a cron session, a non_interactive session, and one normal interactive session.
	for _, s := range []struct {
		id, agentID, scopeKey string
		nonInteractive        int
	}{
		{"s-agency", "agency", "agency:abc123", 0},
		{"s-cron", "default", "cron:daily-check", 0},
		{"s-nonint", "default", "telegram:999", 1},
		{"s-user", "duncan", "telegram:12345", 0},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO sessions (id, agent_id, scope_key, status, non_interactive) VALUES (?, ?, ?, 'active', ?)`,
			s.id, s.agentID, s.scopeKey, s.nonInteractive,
		); err != nil {
			t.Fatalf("insert session %s: %v", s.id, err)
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'user', 'hello world', ?)`,
			"u-"+s.id, s.id, now,
		); err != nil {
			t.Fatalf("insert user msg %s: %v", s.id, err)
		}
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, 'assistant', 'reply', ?)`,
			"a-"+s.id, s.id, now+1000,
		); err != nil {
			t.Fatalf("insert assistant msg %s: %v", s.id, err)
		}
	}

	factUnits, err := NewFactRepository(store).PendingFactUnits(ctx, 20, 3, false)
	if err != nil {
		t.Fatalf("PendingFactUnits: %v", err)
	}
	if len(factUnits) != 1 || factUnits[0].SessionID != "s-user" {
		t.Fatalf("PendingFactUnits = %+v, want only s-user", factUnits)
	}

	episodes, err := NewEpisodeSummaryRepository(store).PendingEpisodes(ctx, 20, 3, 0)
	if err != nil {
		t.Fatalf("PendingEpisodes: %v", err)
	}
	if len(episodes) != 1 || episodes[0].SessionID != "s-user" {
		t.Fatalf("PendingEpisodes = %+v, want only s-user", episodes)
	}
}
