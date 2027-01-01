package botcmd

import (
	"context"
	"testing"

	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// /clear must be REAL, not a no-op: it archives the current active session so the next
// message in the same scope resolves to a FRESH session with empty context. The old cmdClear
// returned the same session ID and archived nothing, so "clear" kept every prior message —
// the amplifier for the recall loop this release cures (#18). Encodes WHY: an archived current
// session forces FindActiveSession to miss, so the scope gets a new session next turn.
func TestClearCommand_ArchivesSessionAndReResolvesFresh(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	const agent, scope = "a1", "scope-clear"

	dbSess, err := store.FindOrCreateSession(ctx, agent, scope)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	h := NewBotCommandHandler(nil, store)
	sess := session.New(dbSess.ID, agent, "Bot")
	result, ok := h.TryHandle(ctx, "/clear", sess)
	if !ok {
		t.Fatal("/clear should match a bot command")
	}
	if result == nil || result.Content == "" {
		t.Fatal("/clear should return a confirmation outcome")
	}

	// The turn's session is now archived.
	got, err := store.GetSession(ctx, dbSess.ID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.Status != "archived" {
		t.Errorf("expected cleared session to be archived, got status=%q", got.Status)
	}

	// The scope re-resolves to a DIFFERENT (fresh) session — proving context is actually reset.
	fresh, err := store.FindOrCreateSession(ctx, agent, scope)
	if err != nil {
		t.Fatalf("re-resolve session: %v", err)
	}
	if fresh.ID == dbSess.ID {
		t.Errorf("expected a fresh session after /clear, got the archived one back (%s)", fresh.ID)
	}
}
