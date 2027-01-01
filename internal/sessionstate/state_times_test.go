package sessionstate

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/db"
)

// The session payloads are what the dashboard and the API clients read. Every time field in them
// is a timestamp string a client can parse, never the raw storage form: sessions, turns and
// session_messages hold epoch ms (KOP-434), so an unconverted column would reach the client as
// the digits "1764..." and every "last seen" reading in the interface would be wrong.
func openStateTestStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func mustParseTime(t *testing.T, field, value string) {
	t.Helper()
	if _, err := time.Parse(time.RFC3339, value); err != nil {
		t.Errorf("%s must be a timestamp a client can parse; got %q", field, value)
	}
}

func TestReadSessions_ReturnsParsableTimes(t *testing.T) {
	store := openStateTestStore(t)
	ctx := context.Background()

	created, err := CreateSession(ctx, store, "agent1", "api")
	if err != nil {
		t.Fatal(err)
	}
	id := created["id"].(string)

	out, err := ReadSessions(ctx, store, 10)
	if err != nil {
		t.Fatal(err)
	}
	list := out["sessions"].([]any)
	if len(list) != 1 {
		t.Fatalf("want the one session just created, got %d", len(list))
	}
	s := list[0].(map[string]any)
	for _, f := range []string{"created_at", "updated_at", "last_activity_at"} {
		mustParseTime(t, "ReadSessions "+f, s[f].(string))
	}

	one, err := ReadSession(ctx, store, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"created_at", "updated_at"} {
		mustParseTime(t, "ReadSession "+f, one[f].(string))
	}
}

func TestReadMessages_ReturnsParsableTimes(t *testing.T) {
	store := openStateTestStore(t)
	ctx := context.Background()

	created, err := CreateSession(ctx, store, "agent1", "api")
	if err != nil {
		t.Fatal(err)
	}
	id := created["id"].(string)
	if err := db.NewSessionRepository(store).StoreMessage(ctx, db.NewID(), id, "user", "Hello"); err != nil {
		t.Fatal(err)
	}

	out, err := ReadMessages(ctx, store, id, 10)
	if err != nil {
		t.Fatal(err)
	}
	msgs := out["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("want the one message just stored, got %d", len(msgs))
	}
	mustParseTime(t, "ReadMessages created_at", msgs[0].(map[string]any)["created_at"].(string))
}
