// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/testutil"
)

func TestSearchTraces(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s2', 'a2', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t2', 's2')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, created_at)
		 VALUES ('pt1', 't1', 's1', 'api', 250, '[{"tool":"search_files"}]', '{"guard":"approval"}', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, created_at)
		 VALUES ('pt2', 't2', 's2', 'chat', 50, '[{"tool":"web_search"}]', '{"guard":"none"}', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES ('tc1', 't1', 'search_files', '{}', 'success', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES ('tc2', 't2', 'web_search', '{}', 'success', datetime('now'))`)

	req := httptest.NewRequest("GET", "/api/traces/search?tool_name=search_files&guard_name=approval&min_duration_ms=100", nil)
	rec := httptest.NewRecorder()
	SearchTraces(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["route_family"] != "traces" {
		t.Fatalf("route_family = %v, want traces", body["route_family"])
	}
	if body["artifact"] != "trace_search_results" {
		t.Fatalf("artifact = %v, want trace_search_results", body["artifact"])
	}
	if body["fidelity"] != "summary_search" {
		t.Fatalf("fidelity = %v, want summary_search", body["fidelity"])
	}
	if body["count"] != float64(1) {
		t.Fatalf("count = %v, want 1", body["count"])
	}
	results := body["results"].([]any)
	first := results[0].(map[string]any)
	if first["turn_id"] != "t1" {
		t.Errorf("turn_id = %v, want t1", first["turn_id"])
	}
}

func TestSearchTraces_ToolFilterUsesExactToolCalls(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s2', 'a2', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t2', 's2')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, created_at)
		 VALUES ('pt1', 't1', 's1', 'api', 250, '[{"tool":"search_files_backup"}]', '{"guard":"approval"}', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, created_at)
		 VALUES ('pt2', 't2', 's2', 'api', 250, '[{"tool":"search_files"}]', '{"guard":"approval"}', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES ('tc1', 't1', 'search_files_backup', '{}', 'success', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES ('tc2', 't2', 'search_files', '{}', 'success', datetime('now'))`)

	req := httptest.NewRequest("GET", "/api/traces/search?tool_name=search_files", nil)
	rec := httptest.NewRecorder()
	SearchTraces(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["route_family"] != "traces" {
		t.Fatalf("route_family = %v, want traces", body["route_family"])
	}
	if body["count"] != float64(1) {
		t.Fatalf("count = %v, want 1", body["count"])
	}
	results := body["results"].([]any)
	first := results[0].(map[string]any)
	if first["turn_id"] != "t2" {
		t.Fatalf("turn_id = %v, want t2", first["turn_id"])
	}
}

func TestSearchTraces_GuardFilterAppliesBeforeLimit(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s2', 'a2', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t2', 's2')`)

	// Newer row does NOT match the guard filter.
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, created_at)
		 VALUES ('pt1', 't1', 's1', 'api', 250, '[{"tool":"search_files"}]', '{"guard":"none"}', datetime('now'))`)
	// Older row DOES match the guard filter.
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, created_at)
		 VALUES ('pt2', 't2', 's2', 'api', 250, '[{"tool":"search_files"}]', '{"guard":"approval"}', datetime('now', '-1 second'))`)

	req := httptest.NewRequest("GET", "/api/traces/search?guard_name=approval&limit=1", nil)
	rec := httptest.NewRecorder()
	SearchTraces(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["route_family"] != "traces" {
		t.Fatalf("route_family = %v, want traces", body["route_family"])
	}
	if body["count"] != float64(1) {
		t.Fatalf("count = %v, want 1", body["count"])
	}
	results := body["results"].([]any)
	first := results[0].(map[string]any)
	if first["turn_id"] != "t2" {
		t.Fatalf("turn_id = %v, want t2", first["turn_id"])
	}
}

func TestSetActiveTheme_InvalidTheme(t *testing.T) {
	store := testutil.TempStore(t)

	req := httptest.NewRequest("PUT", "/api/themes/active",
		strings.NewReader(`{"theme_id":"not-a-theme"}`))
	rec := httptest.NewRecorder()
	SetActiveTheme(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["detail"] != "unknown theme_id" {
		t.Fatalf("detail = %v, want unknown theme_id", body["detail"])
	}
}

func TestListDelegations(t *testing.T) {
	store := testutil.TempStore(t)
	// Seed parent rows for FK constraints.
	if _, err := store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('sd1', 'agent1', 'test')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('td1', 'sd1')`); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO delegation_outcomes (id, session_id, turn_id, task_description, assigned_agents_json, pattern, created_at)
		 VALUES ('d1', 'sd1', 'td1', 'test task', '["agent1"]', 'direct', datetime('now'))`); err != nil {
		t.Fatalf("seed delegation: %v", err)
	}

	handler := ListDelegations(store)
	req := httptest.NewRequest("GET", "/api/delegations", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	delegations := body["delegations"].([]any)
	if len(delegations) != 1 {
		t.Errorf("got %d delegations, want 1", len(delegations))
	}
}

func TestGetThrottleStats(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO abuse_events (id, actor_id, origin, channel, signal_type, severity, action_taken, score, created_at)
		 VALUES ('a1', 'user1', 'api', 'web', 'rate_burst', 'low', 'allow', 0.15, datetime('now'))`)

	handler := GetThrottleStats(store)
	req := httptest.NewRequest("GET", "/api/stats/throttle?hours=24", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	if body["total_events"].(float64) != 1 {
		t.Errorf("total_events = %v, want 1", body["total_events"])
	}
}

func TestListTraces(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'agent1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p1', 't1', 's1', 'api', 150, '[{"name":"validation"}]', datetime('now'))`)

	handler := ListTraces(store)
	req := httptest.NewRequest("GET", "/api/traces", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	if body["route_family"] != "traces" {
		t.Fatalf("route_family = %v, want traces", body["route_family"])
	}
	if body["artifact"] != "trace_summary_list" {
		t.Fatalf("artifact = %v, want trace_summary_list", body["artifact"])
	}
	if body["fidelity"] != "summary" {
		t.Fatalf("fidelity = %v, want summary", body["fidelity"])
	}
	traces := body["traces"].([]any)
	if len(traces) != 1 {
		t.Errorf("got %d traces, want 1", len(traces))
	}
	trace := traces[0].(map[string]any)
	if trace["session_id"] != "s1" {
		t.Fatalf("session_id = %v, want s1", trace["session_id"])
	}
	if trace["stage_count"] != float64(1) {
		t.Fatalf("stage_count = %v, want 1", trace["stage_count"])
	}
	stages := trace["stages"].([]any)
	if len(stages) != 1 {
		t.Fatalf("stages = %#v, want one parsed stage", stages)
	}
}

func TestListTraces_QueryFailureReturnsServerError(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE pipeline_traces`); err != nil {
		t.Fatalf("drop pipeline_traces: %v", err)
	}

	handler := ListTraces(store)
	req := httptest.NewRequest("GET", "/api/traces", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
