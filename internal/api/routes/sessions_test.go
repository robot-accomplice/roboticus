package routes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/testutil"
)

func TestListSessions(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('s1', 'agent1', 'test', 'active')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key, status) VALUES ('s2', 'agent1', 'test2', 'active')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)

	handler := ListSessions(store)
	req := httptest.NewRequest("GET", "/api/sessions?agent_id=agent1", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := jsonBody(t, rec)
	sessions := body["sessions"].([]any)
	if len(sessions) < 1 {
		t.Error("should return at least 1 session")
	}
	var sawTurnCount bool
	for _, raw := range sessions {
		session := raw.(map[string]any)
		if session["id"] == "s1" {
			sawTurnCount = true
			if session["turn_count"] != float64(1) {
				t.Fatalf("turn_count = %v, want 1", session["turn_count"])
			}
		}
	}
	if !sawTurnCount {
		t.Fatal("expected seeded session with turn_count")
	}
}

func TestListSessionsIncludesContextInventory(t *testing.T) {
	store := testutil.TempStore(t)
	mustExec := func(query string) {
		t.Helper()
		if _, err := store.ExecContext(bgCtx, query); err != nil {
			t.Fatalf("seed query failed: %v\n%s", err, query)
		}
	}
	mustExec(`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at) VALUES ('s1', 'agent1', 'test', 'active', strftime('%s', '2026-04-28 10:00:00') * 1000, strftime('%s', '2026-04-28 10:01:00') * 1000)`)
	mustExec(`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost, created_at) VALUES ('t1', 's1', 100, 50, 0.0123, strftime('%s', '2026-04-28 10:02:00') * 1000)`)
	mustExec(`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost, created_at) VALUES ('t2', 's1', 25, 75, 0.0042, strftime('%s', '2026-04-28 10:03:00') * 1000)`)
	mustExec(`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES ('m1', 's1', 'user', 'hello', strftime('%s', '2026-04-28 10:04:00') * 1000)`)
	mustExec(`INSERT INTO session_messages (id, session_id, role, content, created_at) VALUES ('m2', 's1', 'assistant', 'hi', strftime('%s', '2026-04-28 10:05:00') * 1000)`)
	mustExec(`INSERT INTO context_snapshots (turn_id, complexity_level, token_budget, created_at) VALUES ('t1', 'L1', 8000, '2026-04-28 10:06:00')`)
	mustExec(`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json, created_at) VALUES ('pt1', 't1', 's1', 'api', 10, '[]', '2026-04-28 10:07:00')`)

	handler := ListSessions(store)
	req := httptest.NewRequest("GET", "/api/sessions", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := jsonBody(t, rec)
	sessions := body["sessions"].([]any)
	for _, raw := range sessions {
		session := raw.(map[string]any)
		if session["id"] != "s1" {
			continue
		}
		if session["turn_count"] != float64(2) {
			t.Fatalf("turn_count = %v, want 2", session["turn_count"])
		}
		if session["message_count"] != float64(2) {
			t.Fatalf("message_count = %v, want 2", session["message_count"])
		}
		if session["trace_count"] != float64(1) {
			t.Fatalf("trace_count = %v, want 1", session["trace_count"])
		}
		if session["snapshot_count"] != float64(1) {
			t.Fatalf("snapshot_count = %v, want 1", session["snapshot_count"])
		}
		if session["total_tokens"] != float64(250) {
			t.Fatalf("total_tokens = %v, want 250", session["total_tokens"])
		}
		if session["total_cost"] == float64(0) {
			t.Fatal("total_cost should be non-zero")
		}
		if session["last_activity_at"] != "2026-04-28T10:07:00Z" {
			t.Fatalf("last_activity_at = %v, want trace timestamp", session["last_activity_at"])
		}
		return
	}
	t.Fatal("expected seeded session")
}

func TestCreateSession(t *testing.T) {
	store := testutil.TempStore(t)
	handler := CreateSession(store)
	body := `{"agent_id":"agent1","scope":"test"}`
	req := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("status = %d", rec.Code)
	}
	result := jsonBody(t, rec)
	if result["id"] == nil || result["id"] == "" {
		t.Error("should return session id")
	}
}

func TestDeleteSession(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('del1', 'agent1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO session_messages (id, session_id, role, content) VALUES ('m1', 'del1', 'user', 'hello')`)

	handler := DeleteSession(store)
	req := httptest.NewRequest("DELETE", "/api/sessions/del1", nil)
	rec := httptest.NewRecorder()
	// chi URL param not set — handler uses chi.URLParam which returns ""
	// Need to test via the handler directly with a valid session ID.
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestGetSessionInsights(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('ins1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost) VALUES ('t1', 'ins1', 100, 50, 0.01)`)

	handler := GetSessionInsights(store)
	req := httptest.NewRequest("GET", "/api/sessions/ins1/insights", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	insights, ok := body["insights"].([]any)
	if !ok {
		t.Fatal("insights should be an array")
	}
	if len(insights) == 0 {
		t.Error("should include insight entries")
	}
}

func TestListSessions_QueryFailureReturnsServerError(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE sessions`); err != nil {
		t.Fatalf("drop sessions: %v", err)
	}

	handler := ListSessions(store)
	req := httptest.NewRequest("GET", "/api/sessions", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// A turn that exhausted its guards is a turn the system could not answer -- it is NOT a server
// fault, and the pipeline has already synthesized the honest sentence the user is owed and hung it
// on the TerminalFailure. Returning 500 with err.Error() instead throws that sentence away and
// ships raw framework wording ("guard retries exhausted: standard inference rejected empty
// assistant content") to whoever asked.
//
// Recorded 2026-08-12, local-chat-host soak, burst-3: this route answered 500 while sibling turns
// of the SAME condition answered 200 with a graceful message, because the other chat entry point
// (AgentMessage) presents terminal failures and this one did not. The divergence is the defect --
// the two chat entry points owe the caller the same failure contract.
func TestPostMessage_TerminalPipelineFailureIsAnsweredNotFiveHundred(t *testing.T) {
	termErr := pipeline.NewTerminalFailure(
		core.NewError(core.ErrGuardExhausted, "standard inference rejected empty assistant content"),
		turndiag.TurnDiagnosticSummary{
			SessionID:     "s-burst",
			TurnID:        "t-burst",
			FinalProvider: "bundled-llama.cpp",
			FinalModel:    "Qwen2.5-3B-Instruct-Q4_K_M.gguf",
		},
		nil,
	)

	handler := PostMessage(&errorRunner{err: termErr}, "Duncan")
	req := httptest.NewRequest("POST", "/api/sessions/s-burst/messages",
		strings.NewReader(`{"content":"pick a colour"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var resp agentMessageResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !strings.Contains(resp.Content, "couldn't get an answer we were confident") {
		t.Fatalf("content = %q, want the platform-voice failure answer", resp.Content)
	}
	// The caller must be able to tell a framework notice from a model answer WITHOUT
	// pattern-matching the prose (KOP-189 (#437)), or a grader scores this as something the model said.
	if resp.ContentOrigin != pipeline.ContentOriginFrameworkFailureNotice {
		t.Fatalf("content_origin = %q, want %q", resp.ContentOrigin, pipeline.ContentOriginFrameworkFailureNotice)
	}
	// The route must be named the SAME way a successful turn names it (provider/model). Reporting a
	// bare model here made the failed turn look like it left the local route: the local-sidecar soak
	// decides "served locally" by looking for the provider in this very field, so a bare model reads
	// as a cloud/Ollama leak and accuses the wrong subsystem.
	if resp.Model != "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf" {
		t.Fatalf("model = %q, want the full provider/model route", resp.Model)
	}
	for _, leaked := range []string{"guard retries exhausted", "rejected empty assistant content"} {
		if strings.Contains(rec.Body.String(), leaked) {
			t.Fatalf("response leaked raw framework wording %q: %s", leaked, rec.Body.String())
		}
	}
}

// The graceful path above must not swallow genuine faults: an error the pipeline did NOT present
// as a terminal turn failure is a real fault and keeps its mapped status, rather than being
// laundered into a 200 "answer" the caller would believe.
func TestPostMessage_NonTerminalErrorKeepsItsMappedStatus(t *testing.T) {
	handler := PostMessage(&errorRunner{err: core.NewError(core.ErrNotFound, "session not found")}, "Duncan")
	req := httptest.NewRequest("POST", "/api/sessions/missing/messages",
		strings.NewReader(`{"content":"hello"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

// The framework-authored marker must reach the WIRE on the success path, because that is where a
// gate reads it. The local-sidecar soak decides "did the model answer this turn" from the response
// body; before this it could only see `content` and the provider, so an honest-limitation notice
// ("I wasn't able to produce an answer") counted as a passing local turn -- 4 of 9 turns in the
// 2026-08-12 run. The marker exists (KOP-189 (#437)) but was set only on the terminal-FAILURE path, and these
// turns finalize normally.
func TestPostMessage_CarriesTheFrameworkAuthoredMarkerOnTheWire(t *testing.T) {
	runner := &captureRunner{outcome: &pipeline.Outcome{
		SessionID:     "s-notice",
		MessageID:     "m-notice",
		Content:       "I wasn't able to produce an answer for that on this attempt. Please ask again, or rephrase it.",
		Model:         "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf",
		ContentOrigin: pipeline.ContentOriginFrameworkFailureNotice,
	}}

	handler := PostMessage(runner, "Duncan")
	req := httptest.NewRequest("POST", "/api/sessions/s-notice/messages", strings.NewReader(`{"content":"Greet me briefly."}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	// Asserted on the raw body, not a decoded struct: the soak greps the bytes, so the JSON key is
	// the contract, and a rename that kept the Go field would silently blind the gate again.
	if !strings.Contains(rec.Body.String(), `"content_origin":"framework_failure_notice"`) {
		t.Fatalf("response does not carry the framework-authored marker: %s", rec.Body.String())
	}
}

// And a model answer carries no marker, so the field means something.
func TestPostMessage_ModelAnsweredTurnCarriesNoMarker(t *testing.T) {
	runner := &captureRunner{outcome: &pipeline.Outcome{
		SessionID: "s-real", MessageID: "m-real", Content: "Blue.",
		Model: "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf",
	}}

	handler := PostMessage(runner, "Duncan")
	req := httptest.NewRequest("POST", "/api/sessions/s-real/messages", strings.NewReader(`{"content":"Name a color."}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if strings.Contains(rec.Body.String(), "content_origin") {
		t.Fatalf("a model answer carries a framework marker: %s", rec.Body.String())
	}
}
