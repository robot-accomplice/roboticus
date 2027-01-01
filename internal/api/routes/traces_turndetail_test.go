package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/testutil"
)

// --- helpers to build chi-routed requests ---

func chiRequest(method, pattern, path string, body string, handler http.HandlerFunc) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	switch method {
	case "GET":
		r.Get(pattern, handler)
	case "PUT":
		r.Put(pattern, handler)
	case "POST":
		r.Post(pattern, handler)
	}
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// ===== traces.go handlers =====

func TestGetTrace_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p1', 't1', 'api', 250, '[{"name":"classify","ms":50}]', datetime('now'))`)

	rec := chiRequest("GET", "/traces/{turn_id}", "/traces/t1", "", GetTrace(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["turn_id"] != "t1" {
		t.Errorf("turn_id = %v, want t1", body["turn_id"])
	}
	if body["total_ms"].(float64) != 250 {
		t.Errorf("total_ms = %v, want 250", body["total_ms"])
	}
	stages, ok := body["stages"].([]any)
	if !ok || len(stages) != 1 {
		t.Errorf("stages = %v, want 1-element array", body["stages"])
	}
}

func TestGetTrace_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	rec := chiRequest("GET", "/traces/{turn_id}", "/traces/nonexistent", "", GetTrace(store))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestGetTrace_InvalidStagesJSON(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p1', 't1', 'api', 100, 'NOT-JSON', datetime('now'))`)

	rec := chiRequest("GET", "/traces/{turn_id}", "/traces/t1", "", GetTrace(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (bad JSON falls back to empty array)", rec.Code)
	}
	body := jsonBody(t, rec)
	stages, ok := body["stages"].([]any)
	if !ok || len(stages) != 0 {
		t.Errorf("stages = %v, want empty array for invalid JSON", body["stages"])
	}
}

func TestGetTrace_HealthAggregateFromStages(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t-ok', 's1')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t-bad', 's1')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t-object-bad', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p-ok', 't-ok', 'api', 100, '[{"name":"classify","outcome":"ok"},{"name":"cache_check","outcome":"miss"}]', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p-bad', 't-bad', 'api', 100, '[{"name":"classify","outcome":"ok"},{"name":"infer","outcome":"error"}]', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p-object-bad', 't-object-bad', 'api', 100, '[{"name":"classify","outcome":"ok"},{"name":"infer","outcome":{"Error":"LlmCallFailed"}}]', datetime('now'))`)

	okRec := chiRequest("GET", "/traces/{turn_id}", "/traces/t-ok", "", GetTrace(store))
	if okRec.Code != http.StatusOK {
		t.Fatalf("ok trace status = %d, want 200", okRec.Code)
	}
	okHealth := jsonBody(t, okRec)["health"].(map[string]any)
	if okHealth["aggregate"] != "positive" {
		t.Fatalf("ok health = %v, want positive", okHealth)
	}

	badRec := chiRequest("GET", "/traces/{turn_id}", "/traces/t-bad", "", GetTrace(store))
	if badRec.Code != http.StatusOK {
		t.Fatalf("bad trace status = %d, want 200", badRec.Code)
	}
	badHealth := jsonBody(t, badRec)["health"].(map[string]any)
	if badHealth["aggregate"] != "negative" {
		t.Fatalf("bad health = %v, want negative", badHealth)
	}

	objectBadRec := chiRequest("GET", "/traces/{turn_id}", "/traces/t-object-bad", "", GetTrace(store))
	if objectBadRec.Code != http.StatusOK {
		t.Fatalf("object bad trace status = %d, want 200", objectBadRec.Code)
	}
	objectBadHealth := jsonBody(t, objectBadRec)["health"].(map[string]any)
	if objectBadHealth["aggregate"] != "negative" {
		t.Fatalf("object bad health = %v, want negative", objectBadHealth)
	}
}

func TestGetReactTrace_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p1', 't1', 'api', 100, '[]', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO react_traces (id, pipeline_trace_id, react_json, created_at)
		 VALUES ('r1', 'p1', '{"steps":[{"thought":"test"}]}', datetime('now'))`)

	rec := chiRequest("GET", "/traces/{turn_id}/react", "/traces/t1/react", "", GetReactTrace(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["pipeline_trace_id"] != "p1" {
		t.Errorf("pipeline_trace_id = %v, want p1", body["pipeline_trace_id"])
	}
	rt, ok := body["react_trace"].(map[string]any)
	if !ok {
		t.Fatal("react_trace is not an object")
	}
	if rt["steps"] == nil {
		t.Error("react_trace.steps should not be nil")
	}
}

func TestGetReactTrace_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	rec := chiRequest("GET", "/traces/{turn_id}/react", "/traces/missing/react", "", GetReactTrace(store))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestExportTrace_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p1', 't1', 'api', 300, '[{"name":"llm","ms":200}]', datetime('now'))`)

	rec := chiRequest("GET", "/traces/{turn_id}/export", "/traces/t1/export", "", ExportTrace(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if ct != "application/json" {
		t.Errorf("Content-Type = %v, want application/json", ct)
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "trace-t1.json") {
		t.Errorf("Content-Disposition = %v, want to contain trace-t1.json", cd)
	}
	body := jsonBody(t, rec)
	if body["turn_id"] != "t1" {
		t.Errorf("turn_id = %v, want t1", body["turn_id"])
	}
}

func TestExportTrace_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	rec := chiRequest("GET", "/traces/{turn_id}/export", "/traces/nope/export", "", ExportTrace(store))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestGetTraceFlow_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO pipeline_traces (id, turn_id, channel, total_ms, stages_json, created_at)
		 VALUES ('p1', 't1', 'api', 400, '[]', datetime('now'))`)

	rec := chiRequest("GET", "/traces/{turn_id}/flow", "/traces/t1/flow", "", GetTraceFlow(store))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["format"] != "flow" {
		t.Errorf("format = %v, want flow", body["format"])
	}
	if body["total_ms"].(float64) != 400 {
		t.Errorf("total_ms = %v, want 400", body["total_ms"])
	}
}

func TestGetTraceFlow_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	rec := chiRequest("GET", "/traces/{turn_id}/flow", "/traces/nope/flow", "", GetTraceFlow(store))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
