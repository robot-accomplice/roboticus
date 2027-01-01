package routes

import (
	"context"
	"testing"

	"roboticus/internal/db"
)

// A rating must land on the turn the reply came from. The dashboard paired replies with turns
// by position, so a turn that produced no reply (a failed turn) moved every later star rating
// onto the turn before it. The server now gives each reply its turn_id.
func TestBuildSessionDetailPayload_PairsReplyWithItsTurn(t *testing.T) {
	store := openProducerTestStore(t)
	ctx := context.Background()
	sid := db.NewID()
	if err := db.NewSessionRepository(store).CreateSession(ctx, sid, "agent1", "api"); err != nil {
		t.Fatal(err)
	}
	// Turn 1 failed: user message, no reply. Turn 2 answered.
	rows := []struct {
		table, id, role string
		ms              int64
	}{
		{"session_messages", "m1", "user", 1000},
		{"turns", "turn-failed", "", 1000},
		{"session_messages", "m2", "user", 2000},
		{"turns", "turn-answered", "", 2000},
		{"session_messages", "m3", "assistant", 3000},
	}
	for _, r := range rows {
		var err error
		if r.table == "turns" {
			_, err = store.ExecContext(ctx, `INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, ?)`, r.id, sid, r.ms)
		} else {
			_, err = store.ExecContext(ctx, `INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, ?, 'x', ?)`, r.id, sid, r.role, r.ms)
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	out, err := BuildSessionDetailPayload(ctx, store, sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range out["messages"].([]map[string]string) {
		if m["role"] == "assistant" && m["turn_id"] != "turn-answered" {
			t.Fatalf("reply turn_id = %q, want turn-answered", m["turn_id"])
		}
		if m["role"] == "user" && m["turn_id"] != "" {
			t.Fatalf("user message got turn_id %q; only replies carry one", m["turn_id"])
		}
	}
}
