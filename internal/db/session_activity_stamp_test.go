package db

import (
	"context"
	"testing"
	"time"
)

// TestStoreAssistantReply_StampsReadableActivityTime guards the one stamp that says a
// conversation is alive. repairAgedExpiredSessions, the memory curation gate and the session
// list all read sessions.updated_at, so a reply that writes an unreadable value makes the
// session permanently live to some readers and permanently stale to others.
func TestStoreAssistantReply_StampsReadableActivityTime(t *testing.T) {
	store := tempStore(t)
	repo := NewSessionRepository(store)
	ctx := context.Background()

	id := NewID()
	if err := repo.CreateSession(ctx, id, "agent1", "api"); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC().Add(-time.Second)
	if err := repo.StoreAssistantReply(ctx, NewID(), id, "Hi there!", "", ""); err != nil {
		t.Fatal(err)
	}

	sess, err := store.GetSession(ctx, id)
	if err != nil {
		t.Fatalf("the session must still be readable after a reply; got %v", err)
	}
	if sess.UpdatedAt.Before(before) {
		t.Errorf("a reply must stamp the session as active now; got %v, which is before the reply at %v",
			sess.UpdatedAt, before)
	}
}
