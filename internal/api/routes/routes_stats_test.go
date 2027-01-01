// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// --- Stats tests ---

func TestGetTransactions(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := t
	_ = ctx
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO transactions (id, tx_type, amount, currency, created_at) VALUES ('tx1', 'credit', 10.5, 'USDC', datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO transactions (id, tx_type, amount, currency, created_at) VALUES ('tx2', 'debit', 3.0, 'USDC', datetime('now'))`)

	handler := GetTransactions(store)
	req := httptest.NewRequest("GET", "/api/stats/transactions?limit=10", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	txns, ok := body["transactions"].([]any)
	if !ok {
		t.Fatal("transactions is not an array")
	}
	if len(txns) != 2 {
		t.Errorf("got %d transactions, want 2", len(txns))
	}
}

func TestGetEfficiency(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached, latency_ms, created_at)
		 VALUES ('c1', 'gpt-4', 'openai', 100, 50, 0.01, 0, 500, datetime('now'))`)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached, latency_ms, created_at)
		 VALUES ('c2', 'gpt-4', 'openai', 200, 100, 0.02, 1, 300, datetime('now'))`)

	handler := GetEfficiency(store)
	req := httptest.NewRequest("GET", "/api/stats/efficiency?period=24h", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["requests"].(float64) != 2 {
		t.Errorf("requests = %v, want 2", body["requests"])
	}
	if body["total_tokens"].(float64) != 450 {
		t.Errorf("total_tokens = %v, want 450", body["total_tokens"])
	}
	if body["cache_hit_rate"].(float64) != 50 {
		t.Errorf("cache_hit_rate = %v, want 50", body["cache_hit_rate"])
	}
}

func TestGetModelSelections(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO model_selection_events (id, turn_id, session_id, agent_id, channel, selected_model, strategy, primary_model, user_excerpt, candidates_json, created_at)
		 VALUES ('ms1', 't1', 's1', 'a1', 'api', 'gpt-4', 'heuristic', 'gpt-4', 'hello', '[]', datetime('now'))`)

	handler := GetModelSelections(store)
	req := httptest.NewRequest("GET", "/api/models/selections", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	events := body["events"].([]any)
	if len(events) != 1 {
		t.Errorf("got %d events, want 1", len(events))
	}
}

func TestGetTimeseries(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, created_at)
		 VALUES ('c1', 'gpt-4', 'openai', 100, 50, 0.01, datetime('now'))`)

	handler := GetTimeseries(store)
	req := httptest.NewRequest("GET", "/api/stats/timeseries?days=1", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	if body["labels"] == nil {
		t.Error("labels should not be nil")
	}
	series, ok := body["series"].(map[string]any)
	if !ok {
		t.Fatal("series is not an object")
	}
	if series["cost_per_hour"] == nil {
		t.Error("cost_per_hour should not be nil")
	}
}

func TestGetRecommendations_ReturnsSignals(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached, latency_ms, created_at)
		 VALUES
		 ('c1', 'gpt-4', 'openai', 3000, 2000, 0.05, 0, 2200, datetime('now')),
		 ('c2', 'gpt-4', 'openai', 3200, 1800, 0.04, 0, 1800, datetime('now'))`)

	handler := GetRecommendations(store)
	req := httptest.NewRequest("GET", "/api/stats/recommendations?period=24h", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	recommendations, ok := body["recommendations"].([]any)
	if !ok {
		t.Fatal("recommendations is not an array")
	}
	if len(recommendations) == 0 {
		t.Fatal("expected non-empty recommendations")
	}
	first, ok := recommendations[0].(map[string]any)
	if !ok {
		t.Fatal("first recommendation is not an object")
	}
	if strings.TrimSpace(first["action"].(string)) == "" {
		t.Fatal("recommendation action should not be blank")
	}
}

func TestGenerateRecommendations_DelegatesToAnalysis(t *testing.T) {
	store := testutil.TempStore(t)
	handler := GenerateRecommendations(store)
	req := httptest.NewRequest("POST", "/api/stats/recommendations/generate", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	recommendations, ok := body["recommendations"].([]any)
	if !ok {
		t.Fatal("recommendations is not an array")
	}
	if len(recommendations) != 1 {
		t.Fatalf("got %d recommendations, want 1", len(recommendations))
	}
	first, ok := recommendations[0].(map[string]any)
	if !ok {
		t.Fatal("first recommendation is not an object")
	}
	if first["category"] != "observability" {
		t.Fatalf("first recommendation category = %v, want observability", first["category"])
	}
	if body["message"] == "" {
		t.Fatal("deep analysis should return a visible message")
	}
	if body["analysis_generated_at"] == "" {
		t.Fatal("deep analysis should return generation timestamp")
	}
	if actions, ok := body["actions"].([]any); !ok || len(actions) == 0 {
		t.Fatalf("deep analysis actions = %v, want non-empty array", body["actions"])
	}
}
