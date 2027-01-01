package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// History is split by topic only for an earlier sitting (see currentSittingStart in the agent
// package). The sitting is decided here, from the stored times: a pause longer than sittingGap
// starts a new sitting. Messages before the last such pause are marked EarlierSitting.
func TestLoadSession_MarksMessagesBeforeALongPause(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})
	ctx := context.Background()

	sessID := db.NewID()
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		sessID, "a1", "test:"+sessID); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	rows := []struct {
		role, content string
		at            time.Time
	}{
		{"user", "dormant morning question", start},
		{"assistant", "dormant morning answer", start.Add(time.Minute)},
		// The pause: longer than sittingGap.
		{"user", "evening question", start.Add(time.Minute + sittingGap + time.Minute)},
		{"assistant", "evening answer", start.Add(2*time.Minute + sittingGap + time.Minute)},
		// A pause shorter than sittingGap stays in the same sitting.
		{"user", "follow-up", start.Add(2*time.Minute + 2*sittingGap)},
	}
	for _, r := range rows {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES (?, ?, ?, ?, ?)`,
			db.NewID(), sessID, r.role, r.content, r.at.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}

	sess, err := pipe.loadSession(ctx, Input{SessionID: sessID, AgentID: "a1", AgentName: "Bot"})
	if err != nil {
		t.Fatalf("loadSession: %v", err)
	}
	msgs := sess.Messages()
	if len(msgs) != len(rows) {
		t.Fatalf("loaded %d messages, want %d", len(msgs), len(rows))
	}
	for i, m := range msgs {
		want := i < 2
		if m.EarlierSitting != want {
			t.Errorf("message %d (%q): EarlierSitting = %v, want %v", i, m.Content, m.EarlierSitting, want)
		}
	}
}
