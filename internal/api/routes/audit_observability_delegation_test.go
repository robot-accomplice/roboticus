// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/testutil"
)

// ---------------------------------------------------------------------------
// observability.go — DelegationOutcomes
//
// The Observability delegation view reads agent_delegation_outcomes — the table the
// orchestrator actually writes (one row per subagent, success = status 'completed',
// no graded quality score). The legacy per-turn delegation_outcomes table it used to
// read was a write-only dead path and has been retired, so these tests seed and assert
// the agent_delegation_outcomes shape.
// ---------------------------------------------------------------------------

func TestDelegationOutcomes_HappyPath(t *testing.T) {
	store := testutil.TempStore(t)

	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO agent_delegation_outcomes (id, parent_task_id, subagent_id, status, result_summary, duration_ms)
		 VALUES ('do1', 'wf1', 'researcher', 'completed', 'summarised the doc', 1200)`); err != nil {
		t.Fatalf("seed completed outcome: %v", err)
	}
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO agent_delegation_outcomes (id, parent_task_id, subagent_id, status, error_message, duration_ms)
		 VALUES ('do2', 'wf1', 'writer', 'failed', 'ran out of budget', 500)`); err != nil {
		t.Fatalf("seed failed outcome: %v", err)
	}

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

	byID := map[string]map[string]any{}
	for _, o := range outcomes {
		m := o.(map[string]any)
		byID[m["id"].(string)] = m
	}
	// success is derived from status: 'completed' -> true, anything else -> false.
	if byID["do1"]["success"] != true {
		t.Errorf("do1 success = %v, want true (status completed)", byID["do1"]["success"])
	}
	if byID["do2"]["success"] != false {
		t.Errorf("do2 success = %v, want false (status failed)", byID["do2"]["success"])
	}
	// pattern carries the raw status so the UI can tell completed/failed/running apart.
	if byID["do1"]["pattern"] != "completed" {
		t.Errorf("do1 pattern = %v, want completed", byID["do1"]["pattern"])
	}
	// agent_delegation_outcomes records no quality score; it must never be invented.
	if _, ok := byID["do1"]["quality_score"]; ok {
		t.Error("quality_score must be absent: agent_delegation_outcomes records no quality")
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

func TestDelegationOutcomes_QueryFailure(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE agent_delegation_outcomes`); err != nil {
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

	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO agent_delegation_outcomes (id, parent_task_id, subagent_id, status, duration_ms)
		 VALUES ('do1', 'wf1', 'researcher', 'completed', 1000)`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO agent_delegation_outcomes (id, parent_task_id, subagent_id, status, duration_ms)
		 VALUES ('do2', 'wf1', 'writer', 'failed', 500)`); err != nil {
		t.Fatalf("seed: %v", err)
	}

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
	// No quality source on agent_delegation_outcomes: avg_quality is honestly 0, not invented.
	if body["avg_quality"].(float64) != 0 {
		t.Errorf("avg_quality = %v, want 0 (no quality recorded)", body["avg_quality"])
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

func TestDelegationStats_QueryFailure(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx, `DROP TABLE agent_delegation_outcomes`); err != nil {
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
