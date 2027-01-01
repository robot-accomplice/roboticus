// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/testutil"
)

// ─── Roster (sub_agents) ───

func TestGetRoster_DefaultAgent(t *testing.T) {
	store := testutil.TempStore(t)
	handler := GetRoster(store, testConfig())
	req := httptest.NewRequest("GET", "/api/roster", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	agents := body["roster"].([]any)
	// Primary agent is always first, even with no subagents.
	if len(agents) != 1 {
		t.Fatalf("expected 1 agent (primary), got %d", len(agents))
	}
	first := agents[0].(map[string]any)
	if first["role"] != "orchestrator" {
		t.Errorf("role = %v, want orchestrator", first["role"])
	}
	if first["state"] != "sleeping" || first["status"] != "sleeping" || first["activity"] != "idle" {
		t.Errorf("primary runtime fields = state %v status %v activity %v, want sleeping/sleeping/idle",
			first["state"], first["status"], first["activity"])
	}
}

func TestGetRoster_WithSeededAgents(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, enabled, role) VALUES ('sa1', 'researcher', 'gpt-4', 1, 'specialist')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, enabled, role) VALUES ('sa2', 'coder', 'claude-3', 0, 'specialist')`)

	handler := GetRoster(store, testConfig())
	req := httptest.NewRequest("GET", "/api/roster", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	agents := body["roster"].([]any)
	// 1 primary + 2 seeded subagents.
	if len(agents) != 3 {
		t.Fatalf("expected 3 agents, got %d", len(agents))
	}
}

func TestRosterAndSubagentListShareProjection(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, enabled, role, display_name, fallback_models_json, skills_json, session_count, status)
		 VALUES ('sa1', 'researcher', 'gpt-4', 1, 'specialist', 'Researcher', '["backup-a"]', '["search"]', 2, 'running')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO skills (id, name, kind, enabled, version, risk_level) VALUES ('sk1', 'search', 'structured', 1, '1.0.0', 'safe')`)

	rosterRec := httptest.NewRecorder()
	GetRoster(store, testConfig()).ServeHTTP(rosterRec, httptest.NewRequest("GET", "/api/roster", nil))
	if rosterRec.Code != http.StatusOK {
		t.Fatalf("roster status = %d, want 200", rosterRec.Code)
	}
	rosterBody := jsonBody(t, rosterRec)
	roster := rosterBody["roster"].([]any)

	listRec := httptest.NewRecorder()
	ListSubagents(store).ServeHTTP(listRec, httptest.NewRequest("GET", "/api/subagents", nil))
	if listRec.Code != http.StatusOK {
		t.Fatalf("subagents status = %d, want 200", listRec.Code)
	}
	listBody := jsonBody(t, listRec)
	subagents := listBody["agents"].([]any)
	if len(subagents) != 1 {
		t.Fatalf("got %d subagents, want 1", len(subagents))
	}

	var rosterSub map[string]any
	for _, raw := range roster {
		agent := raw.(map[string]any)
		if agent["name"] == "researcher" {
			rosterSub = agent
			break
		}
	}
	if rosterSub == nil {
		t.Fatal("researcher missing from roster")
	}
	listSub := subagents[0].(map[string]any)
	for _, key := range []string{"name", "display_name", "model", "role", "status"} {
		if rosterSub[key] != listSub[key] {
			t.Fatalf("%s mismatch: roster=%v list=%v", key, rosterSub[key], listSub[key])
		}
	}
	if rosterSub["role"] != "subagent" || listSub["role"] != "subagent" {
		t.Fatalf("legacy sub_agents row not normalized to subagent role: roster=%v list=%v", rosterSub["role"], listSub["role"])
	}
	if rosterSub["source_role"] != "specialist" || listSub["source_role"] != "specialist" {
		t.Fatalf("legacy source role not preserved: roster=%v list=%v", rosterSub["source_role"], listSub["source_role"])
	}
}

func TestUpdateRosterModel_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, enabled, role) VALUES ('sa1', 'researcher', 'gpt-4', 1, 'specialist')`)

	r := chi.NewRouter()
	r.Put("/roster/{agent}/model", UpdateRosterModel(store))

	req := httptest.NewRequest("PUT", "/roster/researcher/model",
		strings.NewReader(`{"model":"claude-3"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestUpdateRosterModel_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	r := chi.NewRouter()
	r.Put("/roster/{agent}/model", UpdateRosterModel(store))

	req := httptest.NewRequest("PUT", "/roster/nonexistent/model",
		strings.NewReader(`{"model":"claude-3"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestUpdateSubagent_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, enabled, role) VALUES ('sa1', 'researcher', 'gpt-4', 1, 'specialist')`)

	r := chi.NewRouter()
	r.Put("/subagents/{name}", UpdateSubagent(store))

	req := httptest.NewRequest("PUT", "/subagents/researcher",
		strings.NewReader(`{"model":"claude-3","description":"updated desc"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "updated" {
		t.Errorf("status = %v", body["status"])
	}
}

func TestUpdateSubagent_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	r := chi.NewRouter()
	r.Put("/subagents/{name}", UpdateSubagent(store))

	req := httptest.NewRequest("PUT", "/subagents/ghost",
		strings.NewReader(`{"model":"x","description":"y"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestToggleSubagent_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, enabled, role) VALUES ('sa1', 'researcher', 'gpt-4', 1, 'specialist')`)

	r := chi.NewRouter()
	r.Post("/subagents/{name}/toggle", ToggleSubagent(store))

	req := httptest.NewRequest("POST", "/subagents/researcher/toggle", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "toggled" {
		t.Errorf("status = %v", body["status"])
	}
}

func TestToggleSubagent_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	r := chi.NewRouter()
	r.Post("/subagents/{name}/toggle", ToggleSubagent(store))

	req := httptest.NewRequest("POST", "/subagents/ghost/toggle", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestDeleteSubagent_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO sub_agents (id, name, model, enabled, role) VALUES ('sa1', 'researcher', 'gpt-4', 1, 'specialist')`)

	r := chi.NewRouter()
	r.Delete("/subagents/{name}", DeleteSubagent(store))

	req := httptest.NewRequest("DELETE", "/subagents/researcher", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "deleted" {
		t.Errorf("status = %v", body["status"])
	}
}

func TestDeleteSubagent_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	r := chi.NewRouter()
	r.Delete("/subagents/{name}", DeleteSubagent(store))

	req := httptest.NewRequest("DELETE", "/subagents/ghost", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
