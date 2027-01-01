// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/testutil"
)

// ─── Session Detail ───

func TestListSessionTurns_Empty(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'agent1', 'test')`)

	r := chi.NewRouter()
	r.Get("/sessions/{id}/turns", ListSessionTurns(store))

	req := httptest.NewRequest("GET", "/sessions/s1/turns", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	turns := body["turns"].([]any)
	if len(turns) != 0 {
		t.Errorf("expected 0 turns, got %d", len(turns))
	}
}

func TestListSessionTurns_UsesCanonicalTurnIDs(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'agent1', 'test')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at)
		 VALUES ('m1', 's1', 'user', 'hello', strftime('%s', '2026-04-28 10:00:00') * 1000)`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at)
		 VALUES ('m2', 's1', 'assistant', 'hi there', strftime('%s', '2026-04-28 10:01:00') * 1000)`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost, created_at)
		 VALUES ('t1', 's1', 'test-model', 10, 5, 0.001, strftime('%s', '2026-04-28 10:00:01') * 1000)`)

	r := chi.NewRouter()
	r.Get("/sessions/{id}/turns", ListSessionTurns(store))

	req := httptest.NewRequest("GET", "/sessions/s1/turns", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	turns := body["turns"].([]any)
	if len(turns) != 1 {
		t.Fatalf("expected 1 turn, got %d", len(turns))
	}
	first := turns[0].(map[string]any)
	if first["id"] != "t1" {
		t.Fatalf("turn id = %v, want canonical turn id t1", first["id"])
	}
	if first["id"] == "m1" || first["id"] == "m2" {
		t.Fatalf("message id leaked into turn inventory: %v", first["id"])
	}
	if first["content"] != "hello" {
		t.Errorf("content = %v, want nearest user message", first["content"])
	}
}

func TestGetSessionFeedback_Empty(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'agent1', 'test')`)

	r := chi.NewRouter()
	r.Get("/sessions/{id}/feedback", GetSessionFeedback(store))

	req := httptest.NewRequest("GET", "/sessions/s1/feedback", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	fb := body["feedback"].([]any)
	if len(fb) != 0 {
		t.Errorf("expected 0 feedback, got %d", len(fb))
	}
}

func TestGetSessionFeedback_WithData(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'agent1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turn_feedback (id, turn_id, session_id, grade, source, comment, created_at)
		 VALUES ('fb1', 't1', 's1', 4, 'dashboard', 'good response', datetime('now'))`)

	r := chi.NewRouter()
	r.Get("/sessions/{id}/feedback", GetSessionFeedback(store))

	req := httptest.NewRequest("GET", "/sessions/s1/feedback", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	fb := body["feedback"].([]any)
	if len(fb) != 1 {
		t.Fatalf("expected 1 feedback, got %d", len(fb))
	}
	first := fb[0].(map[string]any)
	if first["grade"].(float64) != 4 {
		t.Errorf("grade = %v, want 4", first["grade"])
	}
	if first["comment"] != "good response" {
		t.Errorf("comment = %v", first["comment"])
	}
}

func TestGetSessionInsights_Detailed(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'agent1', 'test')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 100, 50, 0.01)`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost) VALUES ('t2', 's1', 200, 100, 0.02)`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO session_messages (id, session_id, role, content) VALUES ('m1', 's1', 'user', 'hello')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status) VALUES ('tc1', 't1', 'search', '{}', 'success')`)

	r := chi.NewRouter()
	r.Get("/sessions/{id}/insights", GetSessionInsights(store))

	req := httptest.NewRequest("GET", "/sessions/s1/insights", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	insights, ok := body["insights"].([]any)
	if !ok {
		t.Fatal("insights is not an array")
	}
	// The handler returns insights as an array of {severity, message, suggestion} objects.
	// Verify we get at least the base metrics (turn_count, message_count, total_tokens, etc.).
	if len(insights) < 5 {
		t.Errorf("expected at least 5 insight entries, got %d", len(insights))
	}
}

func TestGetSessionInsights_ZeroTurns(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'agent1', 'test')`)

	r := chi.NewRouter()
	r.Get("/sessions/{id}/insights", GetSessionInsights(store))

	req := httptest.NewRequest("GET", "/sessions/s1/insights", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	insights, ok := body["insights"].([]any)
	if !ok {
		t.Fatal("insights is not an array")
	}
	// With zero turns we should still get the base metric entries.
	if len(insights) < 5 {
		t.Errorf("expected at least 5 insight entries, got %d", len(insights))
	}
}

func TestDeleteSession_CascadesMessages(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'agent1', 'test')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO session_messages (id, session_id, role, content) VALUES ('m1', 's1', 'user', 'hello')`)

	r := chi.NewRouter()
	r.Delete("/sessions/{id}", DeleteSession(store))

	req := httptest.NewRequest("DELETE", "/sessions/s1", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "deleted" {
		t.Errorf("status = %v", body["status"])
	}

	// Verify session and messages are gone.
	var count int64
	row := store.QueryRowContext(bgCtx, `SELECT COUNT(*) FROM sessions WHERE id = 's1'`)
	_ = row.Scan(&count)
	if count != 0 {
		t.Errorf("session still exists after delete")
	}
	row = store.QueryRowContext(bgCtx, `SELECT COUNT(*) FROM session_messages WHERE session_id = 's1'`)
	_ = row.Scan(&count)
	if count != 0 {
		t.Errorf("session_messages still exist after delete")
	}
}

// TestDeleteSession_CascadesAllChildren verifies that deleting a session
// removes all dependent records (turns, tool_calls, pipeline_traces, etc.)
// without triggering FK constraint violations.
func TestDeleteSession_CascadesAllChildren(t *testing.T) {
	store := testutil.TempStore(t)
	sid := "cascade-test-session"

	// Create session with full dependency chain:
	// session → messages, turns → tool_calls, pipeline_traces → react_traces
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, 'agent1', 'test')`, sid)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO session_messages (id, session_id, role, content) VALUES ('cm1', ?, 'user', 'hello')`, sid)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turns (id, session_id) VALUES ('ct1', ?)`, sid)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status) VALUES ('ctc1', 'ct1', 'search', '{}', 'success')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json) VALUES ('cpt1', 'ct1', ?, 'test', 100, '[]')`, sid)

	r := chi.NewRouter()
	r.Delete("/sessions/{id}", DeleteSession(store))

	req := httptest.NewRequest("DELETE", "/sessions/"+sid, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	// Verify all records are gone.
	tables := []string{"sessions", "session_messages", "turns", "tool_calls", "pipeline_traces"}
	for _, table := range tables {
		var count int64
		query := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE session_id = ?`, table)
		if table == "tool_calls" {
			query = `SELECT COUNT(*) FROM tool_calls WHERE turn_id = 'ct1'`
		}
		row := store.QueryRowContext(bgCtx, query, sid)
		if table == "tool_calls" {
			row = store.QueryRowContext(bgCtx, query)
		}
		_ = row.Scan(&count)
		if count != 0 {
			t.Errorf("%s: %d rows remain after cascade delete", table, count)
		}
	}
}
