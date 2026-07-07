package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/session"
	"roboticus/testutil"
)

// buildDigestableSession returns a session whose older window carries a
// load-bearing quantitative fact ("160") plus enough turns to compact.
func buildDigestableSession(t *testing.T, store *db.Store) *session.Session {
	t.Helper()
	sessionID := db.NewID()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'test', 'active')`, sessionID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	sess := session.New(sessionID, "test-agent", "test-scope")
	// Older window (will be compacted): includes a load-bearing count.
	sess.AddUserMessage("How many markdown files are under docs?")
	sess.AddAssistantMessage("I scanned the tree. There are 160 markdown files under docs.", nil)
	for i := 0; i < 6; i++ {
		sess.AddUserMessage("Tell me more about the project, please, with lots of filler context.")
		sess.AddAssistantMessage("Sure, here is a long elaboration with filler content and prose.", nil)
	}
	// Recent tail (kept verbatim, not compacted).
	sess.AddUserMessage("What is next?")
	sess.AddAssistantMessage("Next we ship.", nil)
	sess.AddUserMessage("Great.")
	sess.AddAssistantMessage("Acknowledged.", nil)
	return sess
}

// TestRunCompactionDigest_ProducesPreservedDigest proves the runner produces and
// stores a digest whose fact-preservation proof holds (AllPreserved=true), and
// that the load-bearing count survives into the stored digest.
func TestRunCompactionDigest_ProducesPreservedDigest(t *testing.T) {
	store := testutil.TempStore(t)
	mm := NewManager(DefaultConfig(), store)
	sess := buildDigestableSession(t, store)

	mm.RunCompactionDigest(context.Background(), sess.ID, sess.Messages())

	rec, err := db.NewSessionDigestRepository(store).LoadLatest(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("LoadLatest: %v", err)
	}
	if rec == nil {
		t.Fatalf("runner stored no digest for a digestable session")
	}
	if !rec.AllPreserved {
		t.Fatalf("stored digest must have all_preserved=true; proof=%q", rec.ProofSummary)
	}
	if !strings.Contains(rec.DigestMessagesJSON, "160") {
		t.Fatalf("load-bearing count '160' missing from stored digest: %s", rec.DigestMessagesJSON)
	}
	if rec.SourceTokens <= 0 || rec.DigestTokens <= 0 {
		t.Fatalf("token counts must be recorded; src=%d dig=%d", rec.SourceTokens, rec.DigestTokens)
	}
}

// TestRunCompactionDigest_Idempotent proves re-running over the same window
// yields an equivalent digest (same messages, proof still holds). Re-running is
// safe; the latest stored digest is equivalent to the first.
func TestRunCompactionDigest_Idempotent(t *testing.T) {
	store := testutil.TempStore(t)
	mm := NewManager(DefaultConfig(), store)
	sess := buildDigestableSession(t, store)
	repo := db.NewSessionDigestRepository(store)

	mm.RunCompactionDigest(context.Background(), sess.ID, sess.Messages())
	first, err := repo.LoadLatest(context.Background(), sess.ID)
	if err != nil || first == nil {
		t.Fatalf("first run: %v (rec=%v)", err, first)
	}

	mm.RunCompactionDigest(context.Background(), sess.ID, sess.Messages())
	second, err := repo.LoadLatest(context.Background(), sess.ID)
	if err != nil || second == nil {
		t.Fatalf("second run: %v (rec=%v)", err, second)
	}

	if first.DigestMessagesJSON != second.DigestMessagesJSON {
		t.Fatalf("re-run not idempotent:\n first: %s\nsecond: %s", first.DigestMessagesJSON, second.DigestMessagesJSON)
	}
	if !second.AllPreserved {
		t.Fatalf("re-run digest must still satisfy the proof")
	}
}

// TestRunCompactionDigest_NoStore_NoPanic proves the runner is a safe no-op
// without a store (mirrors IngestTurn's guard).
func TestRunCompactionDigest_NoStore_NoPanic(t *testing.T) {
	mm := NewManager(DefaultConfig(), nil)
	mm.RunCompactionDigest(context.Background(), "s", nil)
}

// TestRunCompactionDigest_TooShort_NoDigest proves a short session (no older
// window beyond the kept recent tail) stores nothing.
func TestRunCompactionDigest_TooShort_NoDigest(t *testing.T) {
	store := testutil.TempStore(t)
	mm := NewManager(DefaultConfig(), store)
	sessionID := db.NewID()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'test', 'active')`, sessionID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	sess := session.New(sessionID, "a", "b")
	sess.AddUserMessage("hi")
	sess.AddAssistantMessage("hello", nil)

	mm.RunCompactionDigest(context.Background(), sess.ID, sess.Messages())

	rec, err := db.NewSessionDigestRepository(store).LoadLatest(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("LoadLatest: %v", err)
	}
	if rec != nil {
		t.Fatalf("short session should not produce a digest, got: %+v", rec)
	}
}
