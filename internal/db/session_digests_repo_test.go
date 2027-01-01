package db_test

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func seedDigestSession(t *testing.T, store *db.Store, id string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'test', 'active')`, id); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

// TestSessionDigestRepository_RoundTrip proves a stored digest is returned by
// LoadLatest with every field intact.
func TestSessionDigestRepository_RoundTrip(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	sessionID := db.NewID()
	seedDigestSession(t, store, sessionID)

	repo := db.NewSessionDigestRepository(store)
	want := db.SessionDigestRecord{
		SessionID:          sessionID,
		DigestMessagesJSON: `[{"role":"system","content":"[digest] 160 markdown files"}]`,
		ProofSummary:       "load_bearing=1 preserved=1 missing=0 repairs=0 all_preserved=true",
		AllPreserved:       true,
		SourceTokens:       500,
		DigestTokens:       120,
	}
	if err := repo.Save(ctx, want); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := repo.LoadLatest(ctx, sessionID)
	if err != nil {
		t.Fatalf("LoadLatest: %v", err)
	}
	if got == nil {
		t.Fatalf("LoadLatest returned nil for a session with a stored digest")
	}
	if got.DigestMessagesJSON != want.DigestMessagesJSON {
		t.Errorf("digest json: got %q want %q", got.DigestMessagesJSON, want.DigestMessagesJSON)
	}
	if got.ProofSummary != want.ProofSummary {
		t.Errorf("proof summary: got %q want %q", got.ProofSummary, want.ProofSummary)
	}
	if !got.AllPreserved {
		t.Errorf("all_preserved: got false want true")
	}
	if got.SourceTokens != want.SourceTokens || got.DigestTokens != want.DigestTokens {
		t.Errorf("tokens: got src=%d dig=%d want src=%d dig=%d",
			got.SourceTokens, got.DigestTokens, want.SourceTokens, want.DigestTokens)
	}
}

// TestSessionDigestRepository_LoadLatest_NoneIsEmpty proves "no digest yet" is a
// normal empty result, not an error.
func TestSessionDigestRepository_LoadLatest_NoneIsEmpty(t *testing.T) {
	store := testutil.TempStore(t)
	repo := db.NewSessionDigestRepository(store)
	got, err := repo.LoadLatest(context.Background(), db.NewID())
	if err != nil {
		t.Fatalf("LoadLatest with no rows must not error, got: %v", err)
	}
	if got != nil {
		t.Fatalf("LoadLatest with no rows must return nil, got: %+v", got)
	}
}

// TestSessionDigestRepository_LoadLatest_ReturnsMostRecent proves the latest
// digest wins when several exist for a session.
func TestSessionDigestRepository_LoadLatest_ReturnsMostRecent(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	sessionID := db.NewID()
	seedDigestSession(t, store, sessionID)

	repo := db.NewSessionDigestRepository(store)
	if err := repo.Save(ctx, db.SessionDigestRecord{SessionID: sessionID, DigestMessagesJSON: `["first"]`}); err != nil {
		t.Fatalf("Save first: %v", err)
	}
	if err := repo.Save(ctx, db.SessionDigestRecord{SessionID: sessionID, DigestMessagesJSON: `["second"]`}); err != nil {
		t.Fatalf("Save second: %v", err)
	}
	got, err := repo.LoadLatest(ctx, sessionID)
	if err != nil || got == nil {
		t.Fatalf("LoadLatest: %v (got=%v)", err, got)
	}
	if got.DigestMessagesJSON != `["second"]` {
		t.Errorf("expected most recent digest, got %q", got.DigestMessagesJSON)
	}
}
