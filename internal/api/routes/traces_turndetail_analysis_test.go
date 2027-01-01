// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"testing"

	"roboticus/internal/testutil"
)

func TestGetTurnTools_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, output, status, duration_ms, skill_name, created_at)
		 VALUES ('tc1', 't1', 'web_search', '{"q":"test"}', '{"results":[]}', 'success', 150, 'research', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES ('tc2', 't1', 'calculator', '{"expr":"1+1"}', 'success', datetime('now'))`)

	rec := chiRequest("GET", "/turns/{id}/tools", "/turns/t1/tools", "", GetTurnTools(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	calls, ok := body["tool_calls"].([]any)
	if !ok {
		t.Fatal("tool_calls is not an array")
	}
	if len(calls) != 2 {
		t.Fatalf("got %d tool calls, want 2", len(calls))
	}
	first := calls[0].(map[string]any)
	if first["tool_name"] != "web_search" {
		t.Errorf("first tool_name = %v, want web_search", first["tool_name"])
	}
	if first["output"] != `{"results":[]}` {
		t.Errorf("first output = %v", first["output"])
	}
	if first["duration_ms"].(float64) != 150 {
		t.Errorf("first duration_ms = %v, want 150", first["duration_ms"])
	}
	if first["skill_name"] != "research" {
		t.Errorf("first skill_name = %v, want research", first["skill_name"])
	}
	// Second call has no output, duration_ms, or skill_name.
	second := calls[1].(map[string]any)
	if _, exists := second["output"]; exists {
		t.Error("second call should not have output key")
	}
	if _, exists := second["duration_ms"]; exists {
		t.Error("second call should not have duration_ms key")
	}
	if _, exists := second["skill_name"]; exists {
		t.Error("second call should not have skill_name key")
	}
}

func TestGetTurnTools_Empty(t *testing.T) {
	store := testutil.TempStore(t)
	rec := chiRequest("GET", "/turns/{id}/tools", "/turns/notools/tools", "", GetTurnTools(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	calls := body["tool_calls"].([]any)
	if len(calls) != 0 {
		t.Errorf("got %d tool calls, want 0", len(calls))
	}
}

func TestGetTurnTips_HighTokens(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 5000, 3000, 0.05)`)

	rec := chiRequest("GET", "/turns/{id}/tips", "/turns/t1/tips", "", GetTurnTips(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	tips := body["tips"].([]any)
	if len(tips) != 2 {
		t.Fatalf("got %d tips, want 2 (high input + high output)", len(tips))
	}
}

func TestGetTurnTips_LowTokens(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 100, 50, 0.001)`)

	rec := chiRequest("GET", "/turns/{id}/tips", "/turns/t1/tips", "", GetTurnTips(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	tips := body["tips"].([]any)
	if len(tips) != 0 {
		t.Errorf("got %d tips, want 0 for low tokens", len(tips))
	}
}

func TestGetTurnTips_NoTurnData(t *testing.T) {
	store := testutil.TempStore(t)
	rec := chiRequest("GET", "/turns/{id}/tips", "/turns/missing/tips", "", GetTurnTips(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (returns empty tips for missing turn)", rec.Code)
	}
	body := jsonBody(t, rec)
	tips := body["tips"].([]any)
	if len(tips) != 0 {
		t.Errorf("got %d tips, want 0", len(tips))
	}
}

func TestGetTurnModelSelection_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO model_selection_events
		 (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model,
		  override_model, complexity, candidates_json, attribution, user_excerpt, created_at)
		 VALUES ('ms1', 't1', 's1', 'a1', 'api', 'gpt-4', 'heuristic', 'gpt-3.5',
		         'gpt-4', 'L2', '[{"model":"gpt-4","score":0.9}]', 'complexity_upgrade', 'hello world', datetime('now'))`)

	rec := chiRequest("GET", "/turns/{id}/model-selection", "/turns/t1/model-selection", "", GetTurnModelSelection(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["selected_model"] != "gpt-4" {
		t.Errorf("selected_model = %v, want gpt-4", body["selected_model"])
	}
	if body["strategy"] != "heuristic" {
		t.Errorf("strategy = %v, want heuristic", body["strategy"])
	}
	if body["primary_model"] != "gpt-3.5" {
		t.Errorf("primary_model = %v, want gpt-3.5", body["primary_model"])
	}
	if body["override_model"] != "gpt-4" {
		t.Errorf("override_model = %v, want gpt-4", body["override_model"])
	}
	if body["complexity"] != "L2" {
		t.Errorf("complexity = %v, want L2", body["complexity"])
	}
	if body["attribution"] != "complexity_upgrade" {
		t.Errorf("attribution = %v, want complexity_upgrade", body["attribution"])
	}
	candidates, ok := body["candidates"].([]any)
	if !ok || len(candidates) != 1 {
		t.Errorf("candidates = %v, want 1-element array", body["candidates"])
	}
}

func TestGetTurnModelSelection_MinimalFields(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO model_selection_events
		 (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, created_at)
		 VALUES ('ms1', 't1', 's1', 'a1', 'api', 'gpt-4', 'heuristic', 'gpt-4', 'hi', '[]', datetime('now'))`)

	rec := chiRequest("GET", "/turns/{id}/model-selection", "/turns/t1/model-selection", "", GetTurnModelSelection(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	// Optional fields should be absent.
	if _, exists := body["override_model"]; exists {
		t.Error("override_model should not be present when NULL")
	}
	if _, exists := body["complexity"]; exists {
		t.Error("complexity should not be present when NULL")
	}
	if _, exists := body["attribution"]; exists {
		t.Error("attribution should not be present when NULL")
	}
}

func TestGetTurnModelSelection_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	rec := chiRequest("GET", "/turns/{id}/model-selection", "/turns/missing/model-selection", "", GetTurnModelSelection(store))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestAnalyzeTurn_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 'gpt-4', 1000, 500, 0.02)`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES ('tc1', 't1', 'search', '{}', 'success', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES ('tc2', 't1', 'calc', '{}', 'success', datetime('now'))`)

	rec := chiRequest("GET", "/turns/{id}/analyze", "/turns/t1/analyze", "", AnalyzeTurn(store, nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "complete" {
		t.Errorf("status = %v, want complete", body["status"])
	}
	if body["turn_id"] != "t1" {
		t.Errorf("turn_id = %v, want t1", body["turn_id"])
	}
	tips, ok := body["heuristic_tips"].([]any)
	if !ok {
		t.Fatal("heuristic_tips is not an array")
	}
	// Should have at least analysis string
	analysis, ok := body["analysis"].(string)
	if !ok {
		t.Fatal("analysis should be a string summary")
	}
	if body["summary"] != analysis {
		t.Fatalf("summary = %#v, want analysis alias", body["summary"])
	}
	if _, ok := body["recommendations"].([]any); !ok {
		t.Fatalf("recommendations = %#v, want array", body["recommendations"])
	}
	_ = tips
	_ = analysis
}

func TestAnalyzeTurn_NoTurnData(t *testing.T) {
	store := testutil.TempStore(t)
	rec := chiRequest("GET", "/turns/{id}/analyze", "/turns/missing/analyze", "", AnalyzeTurn(store, nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestAnalyzeTurn_NoToolCalls(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO turns (id, session_id, model, tokens_in, tokens_out, cost) VALUES ('t1', 's1', 'gpt-4', 200, 100, 0.01)`)

	rec := chiRequest("GET", "/turns/{id}/analyze", "/turns/t1/analyze", "", AnalyzeTurn(store, nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "complete" {
		t.Errorf("status = %v, want complete", body["status"])
	}
	// Tips may be empty array or nil — both are valid.
	if tips, ok := body["heuristic_tips"].([]any); ok {
		_ = tips
	}
}
