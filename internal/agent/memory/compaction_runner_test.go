package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/compaction"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// TestRunCompactionDigest_BuildsFromPersistedBase is the Finding-1 regression: the
// producer must build the digest from the SAME persisted session_messages base the
// consumer reloads (db.LoadRecentContextMessages), NOT the live session. The live
// session carries tool results + intermediate ReAct/empty-content assistant turns that
// are never persisted, so a live window indexes a different message at the coverage
// boundary than the consumer reloads -> the fingerprint never matches and the digest is
// discarded unused. Sharing one persisted base is the fix.
func TestRunCompactionDigest_BuildsFromPersistedBase(t *testing.T) {
	store := testutil.TempStore(t)
	mm := NewManager(DefaultConfig(), store)
	ctx := context.Background()
	sid := db.NewID()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'a', 'active')`, sid); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	// Persist ONLY user + final-assistant rows (exactly what the real pipeline persists).
	persist := func(role, content string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, ?, ?)`,
			db.NewID(), sid, role, content); err != nil {
			t.Fatalf("persist: %v", err)
		}
	}
	for i := 0; i < 8; i++ {
		persist("user", "question about the deployment with 42 items")
		persist("assistant", "checking now, here is a longer answer with prose content")
	}

	mm.RunCompactionDigest(ctx, sid)
	rec, err := db.NewSessionDigestRepository(store).LoadLatest(ctx, sid)
	if err != nil || rec == nil {
		t.Fatalf("no digest stored: %v", err)
	}

	// The boundary must anchor to the persisted base the consumer reloads.
	rows, err := store.LoadRecentContextMessages(ctx, sid)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	base := make([]llm.Message, 0, len(rows))
	for _, r := range rows {
		base = append(base, llm.Message{Role: r.Role, Content: r.Content})
	}
	older := base[:len(base)-compactionKeepRecentTurns]
	if rec.SourceMessages != len(older) {
		t.Fatalf("SourceMessages must count the persisted older window; got %d want %d", rec.SourceMessages, len(older))
	}
	if rec.BoundaryFingerprint != compaction.MessageFingerprint(older[len(older)-1]) {
		t.Fatal("boundary fingerprint must anchor to the persisted boundary so the consumer's reload matches")
	}
}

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
	// PERSIST each message to session_messages (the base the producer reloads via
	// LoadRecentContextMessages) AND mirror into the in-memory session — so the test
	// exercises the real produce path, not a hand-built list.
	add := func(role, content string) {
		if _, err := store.ExecContext(context.Background(),
			`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, ?, ?)`,
			db.NewID(), sessionID, role, content); err != nil {
			t.Fatalf("persist message: %v", err)
		}
		if role == "user" {
			sess.AddUserMessage(content)
		} else {
			sess.AddAssistantMessage(content, nil)
		}
	}
	// Older window (will be compacted): includes a load-bearing count.
	add("user", "How many markdown files are under docs?")
	add("assistant", "I scanned the tree. There are 160 markdown files under docs.")
	for i := 0; i < 5; i++ {
		add("user", "Tell me more about the project, please, with lots of filler context.")
		add("assistant", "Sure, here is a long elaboration with filler content and prose.")
	}
	// Recent tail (kept verbatim, not compacted).
	add("user", "What is next?")
	add("assistant", "Next we ship.")
	add("user", "Great.")
	add("assistant", "Acknowledged.")
	return sess
}

// TestRunCompactionDigest_ProducesPreservedDigest proves the runner produces and
// stores a digest whose fact-preservation proof holds (AllPreserved=true), and
// that the load-bearing count survives into the stored digest.
func TestRunCompactionDigest_ProducesPreservedDigest(t *testing.T) {
	store := testutil.TempStore(t)
	mm := NewManager(DefaultConfig(), store)
	sess := buildDigestableSession(t, store)

	mm.RunCompactionDigest(context.Background(), sess.ID)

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

	mm.RunCompactionDigest(context.Background(), sess.ID)
	first, err := repo.LoadLatest(context.Background(), sess.ID)
	if err != nil || first == nil {
		t.Fatalf("first run: %v (rec=%v)", err, first)
	}

	mm.RunCompactionDigest(context.Background(), sess.ID)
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
	// A nil store means there is nowhere to read the window from OR write the digest to, so the
	// contract is a NO-OP.
	//
	// What this can and cannot prove, stated because mutation established it: the `sessionID == ""`
	// half of the guard is DEFENSE IN DEPTH and is not independently observable -- removing it
	// changes nothing, because an empty session id loads no messages and the digest builder bails
	// anyway. The nil-store half is the load-bearing one.
	//
	// The contrast that makes this non-vacuous lives in the sibling tests in this file
	// (TestRunCompactionDigest_ProducesPreservedDigest and _BuildsFromPersistedBase): they prove a
	// REAL session does produce a digest, so "zero rows here" is evidence rather than a foregone
	// conclusion.
	mm := NewManager(DefaultConfig(), nil)
	mm.RunCompactionDigest(context.Background(), "s")

	store := openCompactionStore(t)
	withStore := NewManager(DefaultConfig(), store)
	withStore.RunCompactionDigest(context.Background(), "") // empty session id: also refused

	var n int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM session_digests`).Scan(&n); err != nil {
		t.Fatalf("count session_digests: %v", err)
	}
	if n != 0 {
		t.Errorf("session_digests holds %d row(s) after a nil-store and an empty-session call, want 0", n)
	}
}

func openCompactionStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/compaction.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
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

	mm.RunCompactionDigest(context.Background(), sess.ID)

	rec, err := db.NewSessionDigestRepository(store).LoadLatest(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("LoadLatest: %v", err)
	}
	if rec != nil {
		t.Fatalf("short session should not produce a digest, got: %+v", rec)
	}
}
