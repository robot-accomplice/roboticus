// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/testutil"
)

// ---------------------------------------------------------------------------
// observability.go — DelegationOutcomes
// ---------------------------------------------------------------------------

func TestDelegationOutcomes_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)

	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO delegation_outcomes (id, turn_id, session_id, task_description, subtask_count, pattern, duration_ms, success, quality_score, created_at)
		 VALUES ('do1', 't1', 's1', 'summarise doc', 3, 'fan-out', 1200, 1, 0.95, datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO delegation_outcomes (id, turn_id, session_id, task_description, subtask_count, pattern, duration_ms, success, created_at)
		 VALUES ('do2', 't1', 's1', 'failed task', 1, 'direct', 500, 0, datetime('now'))`)

	handler := DelegationOutcomes(store)
	req := httptest.NewRequest("GET", "/api/observability/delegations?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	outcomes := body["outcomes"].([]any)
	if len(outcomes) != 2 {
		t.Fatalf("got %d outcomes, want 2", len(outcomes))
	}

	// Check first outcome (most recent first due to ORDER BY DESC).
	first := outcomes[0].(map[string]any)
	if first["success"] != true && first["success"] != false {
		t.Errorf("success should be bool, got %T", first["success"])
	}

	// Verify quality_score is present on the row that has it and absent on the other.
	var withScore, withoutScore map[string]any
	for _, o := range outcomes {
		m := o.(map[string]any)
		if m["id"] == "do1" {
			withScore = m
		} else {
			withoutScore = m
		}
	}
	if withScore["quality_score"].(float64) != 0.95 {
		t.Errorf("quality_score = %v, want 0.95", withScore["quality_score"])
	}
	if _, exists := withoutScore["quality_score"]; exists {
		t.Error("expected quality_score to be absent when NULL")
	}
}

func TestDelegationOutcomes_EmptyResult(t *testing.T) {
	store := testutil.TempStore(t)

	handler := DelegationOutcomes(store)
	req := httptest.NewRequest("GET", "/api/observability/delegations", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	outcomes := body["outcomes"].([]any)
	if len(outcomes) != 0 {
		t.Errorf("got %d outcomes, want 0", len(outcomes))
	}
}

func TestDelegationOutcomes_OldSchemaWithoutOptionalColumns(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE delegation_outcomes`); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	if _, err := store.ExecContext(bgCtx, `CREATE TABLE delegation_outcomes (
		id TEXT PRIMARY KEY,
		turn_id TEXT NOT NULL,
		session_id TEXT NOT NULL,
		task_description TEXT NOT NULL,
		pattern TEXT NOT NULL DEFAULT 'none',
		assigned_agents_json TEXT NOT NULL DEFAULT '[]',
		success INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		t.Fatalf("create old table: %v", err)
	}
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO delegation_outcomes (id, turn_id, session_id, task_description, pattern, assigned_agents_json, success)
		 VALUES ('old1', 't1', 's1', 'legacy delegation', 'direct', '["agent-a"]', 1)`); err != nil {
		t.Fatalf("insert old row: %v", err)
	}

	handler := DelegationOutcomes(store)
	req := httptest.NewRequest("GET", "/api/observability/delegations?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	body := jsonBody(t, rec)
	outcomes := body["outcomes"].([]any)
	if len(outcomes) != 1 {
		t.Fatalf("got %d outcomes, want 1", len(outcomes))
	}
	first := outcomes[0].(map[string]any)
	if first["duration_ms"].(float64) != 0 {
		t.Fatalf("duration_ms = %v, want compatibility fallback 0", first["duration_ms"])
	}
	if first["subtask_count"].(float64) != 0 {
		t.Fatalf("subtask_count = %v, want compatibility fallback 0", first["subtask_count"])
	}
	if _, ok := first["quality_score"]; ok {
		t.Fatal("quality_score should be absent for old schema without quality_score")
	}
}

func TestDelegationOutcomes_QueryFailure(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE delegation_outcomes`); err != nil {
		t.Fatalf("drop table: %v", err)
	}

	handler := DelegationOutcomes(store)
	req := httptest.NewRequest("GET", "/api/observability/delegations", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// observability.go — DelegationStats
// ---------------------------------------------------------------------------

func TestDelegationStats_WithData(t *testing.T) {
	store := testutil.TempStore(t)

	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s1', 'a1', 'test')`)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO turns (id, session_id) VALUES ('t1', 's1')`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO delegation_outcomes (id, turn_id, session_id, task_description, subtask_count, pattern, duration_ms, success, quality_score, created_at)
		 VALUES ('do1', 't1', 's1', 'task a', 2, 'fan-out', 1000, 1, 0.9, datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO delegation_outcomes (id, turn_id, session_id, task_description, subtask_count, pattern, duration_ms, success, quality_score, created_at)
		 VALUES ('do2', 't1', 's1', 'task b', 1, 'direct', 500, 0, 0.5, datetime('now'))`)

	handler := DelegationStats(store)
	req := httptest.NewRequest("GET", "/api/observability/delegation-stats", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)

	if body["total_delegations"].(float64) != 2 {
		t.Errorf("total_delegations = %v, want 2", body["total_delegations"])
	}
	if body["successful"].(float64) != 1 {
		t.Errorf("successful = %v, want 1", body["successful"])
	}
	if body["success_rate"].(float64) != 0.5 {
		t.Errorf("success_rate = %v, want 0.5", body["success_rate"])
	}
	// avg_duration_ms = (1000 + 500) / 2 = 750.
	if body["avg_duration_ms"].(float64) != 750 {
		t.Errorf("avg_duration_ms = %v, want 750", body["avg_duration_ms"])
	}
	// avg_quality = (0.9 + 0.5) / 2 = 0.7.
	if body["avg_quality"].(float64) != 0.7 {
		t.Errorf("avg_quality = %v, want 0.7", body["avg_quality"])
	}
}

func TestDelegationStats_Empty(t *testing.T) {
	store := testutil.TempStore(t)

	handler := DelegationStats(store)
	req := httptest.NewRequest("GET", "/api/observability/delegation-stats", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["total_delegations"].(float64) != 0 {
		t.Errorf("total_delegations = %v, want 0", body["total_delegations"])
	}
	if body["success_rate"].(float64) != 0 {
		t.Errorf("success_rate = %v, want 0 when no data", body["success_rate"])
	}
}

func TestDelegationStats_OldSchemaWithoutDurationOrQuality(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE delegation_outcomes`); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	if _, err := store.ExecContext(bgCtx, `CREATE TABLE delegation_outcomes (
		id TEXT PRIMARY KEY,
		turn_id TEXT NOT NULL,
		session_id TEXT NOT NULL,
		task_description TEXT NOT NULL,
		pattern TEXT NOT NULL DEFAULT 'none',
		assigned_agents_json TEXT NOT NULL DEFAULT '[]',
		success INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`); err != nil {
		t.Fatalf("create old table: %v", err)
	}
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO delegation_outcomes (id, turn_id, session_id, task_description, assigned_agents_json, success)
		 VALUES ('old1', 't1', 's1', 'legacy delegation', '["agent-a"]', 1)`); err != nil {
		t.Fatalf("insert old row: %v", err)
	}

	handler := DelegationStats(store)
	req := httptest.NewRequest("GET", "/api/observability/delegation-stats", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	body := jsonBody(t, rec)
	if body["total_delegations"].(float64) != 1 {
		t.Fatalf("total_delegations = %v, want 1", body["total_delegations"])
	}
	if body["avg_duration_ms"].(float64) != 0 {
		t.Fatalf("avg_duration_ms = %v, want compatibility fallback 0", body["avg_duration_ms"])
	}
	if body["avg_quality"].(float64) != 0 {
		t.Fatalf("avg_quality = %v, want compatibility fallback 0", body["avg_quality"])
	}
}

func TestDelegationStats_QueryFailure(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE delegation_outcomes`); err != nil {
		t.Fatalf("drop table: %v", err)
	}

	handler := DelegationStats(store)
	req := httptest.NewRequest("GET", "/api/observability/delegation-stats", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
