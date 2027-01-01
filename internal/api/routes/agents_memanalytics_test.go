package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/version"
	"roboticus/internal/testutil"
)

// ---------------------------------------------------------------------------
// Agents
// ---------------------------------------------------------------------------

func TestListAgents_Empty(t *testing.T) {
	store := testutil.TempStore(t)
	handler := ListAgents(store)
	req := httptest.NewRequest("GET", "/api/agents", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	agents := body["agents"].([]any)
	if len(agents) != 1 {
		t.Errorf("got %d agents, want primary orchestrator only", len(agents))
	}
	first := agents[0].(map[string]any)
	if first["role"] != "orchestrator" {
		t.Errorf("role = %v, want orchestrator", first["role"])
	}
}

func TestListAgents_WithData(t *testing.T) {
	store := testutil.TempStore(t)
	_, err := store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, display_name, model, role, description, enabled, created_at)
		 VALUES ('a1', 'coder', 'Coder Agent', 'gpt-4', 'specialist', 'writes code', 1, datetime('now'))`)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, err = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, role, enabled, created_at)
		 VALUES ('a2', 'reviewer', 'claude-3', 'reviewer', 0, datetime('now'))`)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	handler := ListAgents(store)
	req := httptest.NewRequest("GET", "/api/agents", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	agents := body["agents"].([]any)
	if len(agents) != 3 {
		t.Errorf("got %d agents, want orchestrator + 2 subagents", len(agents))
	}

	// First result is always the operator-facing orchestrator.
	first := agents[0].(map[string]any)
	if first["role"] != "orchestrator" {
		t.Errorf("first role = %v, want orchestrator", first["role"])
	}
	for _, raw := range agents[1:] {
		agent := raw.(map[string]any)
		if agent["role"] != "subagent" {
			t.Fatalf("sub_agents row %q role = %v, want normalized subagent", agent["name"], agent["role"])
		}
		if agent["source_role"] == "" {
			t.Fatalf("sub_agents row %q missing source_role metadata", agent["name"])
		}
	}
}

func TestListAgents_DBError(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE sub_agents`); err != nil {
		t.Fatalf("drop: %v", err)
	}

	handler := ListAgents(store)
	req := httptest.NewRequest("GET", "/api/agents", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// chiReq creates an httptest request with a chi URL parameter injected.
func chiReq(method, url, paramKey, paramVal string) *http.Request {
	req := httptest.NewRequest(method, url, nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(paramKey, paramVal)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	return req
}

func TestStartAgent_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, role, enabled, created_at)
		 VALUES ('a1', 'coder', 'gpt-4', 'specialist', 0, datetime('now'))`)

	handler := StartAgent(store)
	req := chiReq("POST", "/api/agents/a1/start", "id", "a1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "running" {
		t.Errorf("status = %v, want running", body["status"])
	}

	// Verify DB.
	var enabled int
	row := store.QueryRowContext(bgCtx, `SELECT enabled FROM sub_agents WHERE id = 'a1'`)
	if err := row.Scan(&enabled); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if enabled != 1 {
		t.Errorf("enabled = %d, want 1", enabled)
	}
}

func TestStartAgent_ByName(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, role, enabled, created_at)
		 VALUES ('a1', 'coder', 'gpt-4', 'specialist', 0, datetime('now'))`)

	handler := StartAgent(store)
	req := chiReq("POST", "/api/agents/coder/start", "id", "coder")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestStartAgent_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	handler := StartAgent(store)
	req := chiReq("POST", "/api/agents/missing/start", "id", "missing")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestStopAgent_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, role, enabled, created_at)
		 VALUES ('a1', 'coder', 'gpt-4', 'specialist', 1, datetime('now'))`)

	handler := StopAgent(store)
	req := chiReq("POST", "/api/agents/a1/stop", "id", "a1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "stopped" {
		t.Errorf("status = %v, want stopped", body["status"])
	}

	// Verify DB.
	var enabled int
	row := store.QueryRowContext(bgCtx, `SELECT enabled FROM sub_agents WHERE id = 'a1'`)
	if err := row.Scan(&enabled); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if enabled != 0 {
		t.Errorf("enabled = %d, want 0", enabled)
	}
}

func TestStopAgent_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	handler := StopAgent(store)
	req := chiReq("POST", "/api/agents/missing/stop", "id", "missing")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// A2AHello
// ---------------------------------------------------------------------------

func TestA2AHello(t *testing.T) {
	handler := A2AHello()
	req := httptest.NewRequest("GET", "/.well-known/a2a", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["name"] != "roboticus" {
		t.Errorf("name = %v, want roboticus", body["name"])
	}
	// The card must report the running build, not a literal: it said "0.1.0" for every release.
	if body["version"] != version.Version {
		t.Errorf("version = %v, want version.Version %q", body["version"], version.Version)
	}
	if body["protocol"] != "a2a/1.0" {
		t.Errorf("protocol = %v, want a2a/1.0", body["protocol"])
	}
	caps, ok := body["capabilities"].([]any)
	if !ok || len(caps) == 0 {
		t.Fatal("capabilities missing or empty")
	}
}
