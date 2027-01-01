package testutil

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/db"
)

// --- MockHTTPServer ---

// MockLLMServer creates an httptest.Server that responds to LLM API calls.
// The handler receives the parsed request body and returns a configured response.
func MockLLMServer(t *testing.T, handler func(body map[string]any) (int, any)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)

		status, resp := handler(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// --- Seed Helpers ---

// SeedSession creates a test session and returns its ID.
func SeedSession(t *testing.T, store *db.Store, agentID, scopeKey string) string {
	t.Helper()
	id := db.NewID()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		id, agentID, scopeKey)
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}
	return id
}

// SeedMessage adds a message to a session.
func SeedMessage(t *testing.T, store *db.Store, sessionID, role, content string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, ?, ?)`,
		db.NewID(), sessionID, role, content)
	if err != nil {
		t.Fatalf("seed message: %v", err)
	}
}

// SeedWorkingMemory adds entries to working_memory.
func SeedWorkingMemory(t *testing.T, store *db.Store, sessionID string, entries []string) {
	t.Helper()
	for _, entry := range entries {
		_, err := store.ExecContext(context.Background(),
			`INSERT INTO working_memory (id, session_id, entry_type, content) VALUES (?, ?, 'note', ?)`,
			db.NewID(), sessionID, entry)
		if err != nil {
			t.Fatalf("seed working memory: %v", err)
		}
	}
}

// SeedEpisodicMemory adds entries to episodic_memory.
func SeedEpisodicMemory(t *testing.T, store *db.Store, entries []string) {
	t.Helper()
	for _, entry := range entries {
		_, err := store.ExecContext(context.Background(),
			`INSERT INTO episodic_memory (id, classification, content) VALUES (?, 'test', ?)`,
			db.NewID(), entry)
		if err != nil {
			t.Fatalf("seed episodic memory: %v", err)
		}
	}
}

// SeedSemanticMemory adds a key-value pair to semantic_memory. The
// resulting row is NOT canonical by default — pass through
// SeedCanonicalSemanticMemory when a test needs an authoritative source.
func SeedSemanticMemory(t *testing.T, store *db.Store, category, key, value string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO semantic_memory (id, category, key, value) VALUES (?, ?, ?, ?)`,
		db.NewID(), category, key, value)
	if err != nil {
		t.Fatalf("seed semantic memory: %v", err)
	}
}

// SeedCanonicalSemanticMemory adds an explicitly canonical semantic_memory
// row with a caller-supplied source_label. This is the helper every test
// that relies on canonical-source behaviour should use — after the
// Milestone 3 follow-on, canonical is a persisted caller-asserted flag,
// not an inference from category/key contents.
func SeedCanonicalSemanticMemory(t *testing.T, store *db.Store, category, key, value, sourceLabel string) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO semantic_memory (id, category, key, value, confidence,
		   is_canonical, source_label, asserter_id, version)
		 VALUES (?, ?, ?, ?, 0.95, 1, ?, 'testutil', 1)`,
		db.NewID(), category, key, value, sourceLabel)
	if err != nil {
		t.Fatalf("seed canonical semantic memory: %v", err)
	}
}

// SeedProceduralMemory adds tool stats.
func SeedProceduralMemory(t *testing.T, store *db.Store, toolName string, successes, failures int) {
	t.Helper()
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO procedural_memory (id, name, steps, success_count, failure_count) VALUES (?, ?, '', ?, ?)`,
		db.NewID(), toolName, successes, failures)
	if err != nil {
		t.Fatalf("seed procedural memory: %v", err)
	}
}
