package db

import (
	"context"
	"testing"
)

// KOP-435. A user message without its turn, or an assistant reply without its session
// stamp, is a half-written turn: history shows a message that no turn owns, or the
// session list orders by a stale updated_at. Each pair must land together or not at
// all. A trigger makes the SECOND statement fail, so a test that sees the first row
// proves the pair ran outside one transaction.

func seedTxSession(t *testing.T, s *Store, id string) {
	t.Helper()
	if _, err := s.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, 'a', 'k')`, id); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func failNext(t *testing.T, s *Store, trigger string) {
	t.Helper()
	if _, err := s.ExecContext(context.Background(), trigger); err != nil {
		t.Fatalf("create failing trigger: %v", err)
	}
}

func countRows(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

func TestStoreUserTurn_WritesMessageAndTurn(t *testing.T) {
	s := openTestStore(t)
	seedTxSession(t, s, "s1")
	repo := NewSessionRepository(s)

	err := repo.StoreUserTurn(context.Background(),
		UserMessage{ID: "m1", SessionID: "s1", Content: "hi", TopicTag: "t"}, "turn1")
	if err != nil {
		t.Fatalf("StoreUserTurn: %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM session_messages WHERE id = 'm1' AND role = 'user'`); n != 1 {
		t.Fatalf("user message rows = %d, want 1", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM turns WHERE id = 'turn1' AND session_id = 's1'`); n != 1 {
		t.Fatalf("turn rows = %d, want 1", n)
	}
}

func TestStoreUserTurn_TurnFailureLeavesNoMessage(t *testing.T) {
	s := openTestStore(t)
	seedTxSession(t, s, "s1")
	failNext(t, s, `CREATE TRIGGER fail_turn BEFORE INSERT ON turns BEGIN SELECT RAISE(ABORT, 'turn insert refused'); END`)
	repo := NewSessionRepository(s)

	err := repo.StoreUserTurn(context.Background(),
		UserMessage{ID: "m1", SessionID: "s1", Content: "hi"}, "turn1")
	if err == nil {
		t.Fatal("StoreUserTurn returned nil although the turn insert failed")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM session_messages WHERE id = 'm1'`); n != 0 {
		t.Fatalf("user message rows = %d after a failed turn insert, want 0: the message has no turn", n)
	}
}

func TestStoreAssistantReply_StampsSession(t *testing.T) {
	s := openTestStore(t)
	seedTxSession(t, s, "s1")
	if _, err := s.ExecContext(context.Background(),
		`UPDATE sessions SET updated_at = '2000-01-01 00:00:00' WHERE id = 's1'`); err != nil {
		t.Fatal(err)
	}
	repo := NewSessionRepository(s)

	if err := repo.StoreAssistantReply(context.Background(), "a1", "s1", "answer", ""); err != nil {
		t.Fatalf("StoreAssistantReply: %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM session_messages WHERE id = 'a1' AND role = 'assistant'`); n != 1 {
		t.Fatalf("assistant rows = %d, want 1", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM sessions WHERE id = 's1' AND updated_at = '2000-01-01 00:00:00'`); n != 0 {
		t.Fatal("sessions.updated_at not stamped by the reply")
	}
}

func TestStoreAssistantReply_StampFailureLeavesNoReply(t *testing.T) {
	s := openTestStore(t)
	seedTxSession(t, s, "s1")
	failNext(t, s, `CREATE TRIGGER fail_stamp BEFORE UPDATE ON sessions BEGIN SELECT RAISE(ABORT, 'stamp refused'); END`)
	repo := NewSessionRepository(s)

	if err := repo.StoreAssistantReply(context.Background(), "a1", "s1", "answer", ""); err == nil {
		t.Fatal("StoreAssistantReply returned nil although the session stamp failed")
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM session_messages WHERE id = 'a1'`); n != 0 {
		t.Fatalf("assistant rows = %d after a failed stamp, want 0", n)
	}
}
