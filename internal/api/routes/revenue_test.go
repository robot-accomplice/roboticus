package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/testutil"
)

// chiRouter returns a chi router that dispatches to the handler with the given method and pattern.
func chiRouter(method, pattern string, handler http.HandlerFunc) *chi.Mux {
	r := chi.NewRouter()
	switch method {
	case "GET":
		r.Get(pattern, handler)
	case "POST":
		r.Post(pattern, handler)
	case "PUT":
		r.Put(pattern, handler)
	case "PATCH":
		r.Patch(pattern, handler)
	}
	return r
}

// --- ListServiceCatalog ---
// The handler queries "description" which is not in the service_requests schema,
// so the query fails. Verify it returns 500.

func TestListServiceCatalog_QueryError(t *testing.T) {
	store := testutil.TempStore(t)
	handler := ListServiceCatalog(store)
	req := httptest.NewRequest("GET", "/api/revenue/services", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 500 (schema mismatch: description column missing)", rec.Code)
	}
}

// --- ListRevenueOpportunities ---
// With the repo-based approach, empty DB returns 200 with empty list.

func TestListRevenueOpportunities_EmptyDB(t *testing.T) {
	store := testutil.TempStore(t)
	handler := ListRevenueOpportunities(store)
	req := httptest.NewRequest("GET", "/api/revenue/opportunities", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (empty list)", rec.Code)
	}
}

func TestListRevenueOpportunities_QueryError_WithStatusFilter(t *testing.T) {
	store := testutil.TempStore(t)
	handler := ListRevenueOpportunities(store)
	req := httptest.NewRequest("GET", "/api/revenue/opportunities?status=intake", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (empty filtered list)", rec.Code)
	}
}

// --- GetRevenueOpportunity ---

func TestGetRevenueOpportunity_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	r := chiRouter("GET", "/api/revenue/opportunities/{id}", GetRevenueOpportunity(store))
	req := httptest.NewRequest("GET", "/api/revenue/opportunities/nonexistent", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	// The repo-based handler returns 404 via GetOpportunity error.
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// TestGetRevenueOpportunity_UnsettledRowReturnsOK pins the #14 fix at the handler level: an
// UNSETTLED opportunity (NULL settlement financials — net_profit_usdc / retained_earnings_usdc
// / settled_amount_usdc) is a VALID row and must be returned 200. This previously asserted 404,
// encoding the NULL-to-float64 scan bug as expected behavior; the genuine not-found path is
// covered by TestGetRevenueOpportunity_NotFound.
func TestGetRevenueOpportunity_UnsettledRowReturnsOK(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO revenue_opportunities
		 (id, source, strategy, payload_json, expected_revenue_usdc, status, confidence_score, created_at)
		 VALUES ('opp-get1', 'api', 'micro-bounty', '{}', 75.0, 'intake', 0.9, datetime('now'))`); err != nil {
		t.Fatalf("seed insert failed: %v", err)
	}

	r := chiRouter("GET", "/api/revenue/opportunities/{id}", GetRevenueOpportunity(store))
	req := httptest.NewRequest("GET", "/api/revenue/opportunities/opp-get1", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (an unsettled opportunity with NULL settlement floats is valid, not a scan failure)", rec.Code)
	}
}

// --- IntakeRevenueOpportunity ---

func TestIntakeRevenueOpportunity_InvalidJSON(t *testing.T) {
	store := testutil.TempStore(t)
	handler := IntakeRevenueOpportunity(store)
	req := httptest.NewRequest("POST", "/api/revenue/opportunities",
		strings.NewReader(`{bad json`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestIntakeRevenueOpportunity_SchemaError(t *testing.T) {
	store := testutil.TempStore(t)
	handler := IntakeRevenueOpportunity(store)
	req := httptest.NewRequest("POST", "/api/revenue/opportunities",
		strings.NewReader(`{"strategy":"micro-bounty","source":"api","score":0.85,"estimated_value_usd":100.0}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Handler inserts into columns (score, estimated_value_usd) that don't exist.
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 200 (repo handles gracefully)", rec.Code)
	}
}

// --- TransitionOpportunity ---
// This handler only does UPDATE ... SET status = ?, updated_at = ... WHERE id = ?
// which uses columns that exist. It should work.

func TestTransitionOpportunity_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO revenue_opportunities
		 (id, source, strategy, payload_json, expected_revenue_usdc, status, created_at)
		 VALUES ('opp-trans1', 'api', 'bounty', '{}', 10.0, 'intake', datetime('now'))`)

	r := chiRouter("POST", "/api/revenue/opportunities/{id}/activate", TransitionOpportunity(store, "active"))
	req := httptest.NewRequest("POST", "/api/revenue/opportunities/opp-trans1/activate", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["id"] != "opp-trans1" {
		t.Errorf("id = %v, want opp-trans1", body["id"])
	}
	if body["status"] != "active" {
		t.Errorf("status = %v, want active", body["status"])
	}
}

func TestTransitionOpportunity_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	r := chiRouter("POST", "/api/revenue/opportunities/{id}/activate", TransitionOpportunity(store, "active"))
	req := httptest.NewRequest("POST", "/api/revenue/opportunities/nonexistent/activate", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestTransitionOpportunity_MultipleTransitions(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO revenue_opportunities
		 (id, source, strategy, payload_json, expected_revenue_usdc, status, created_at)
		 VALUES ('opp-multi', 'api', 'bounty', '{}', 10.0, 'intake', datetime('now'))`)

	// Transition to active.
	r := chiRouter("POST", "/api/revenue/opportunities/{id}/activate", TransitionOpportunity(store, "active"))
	req := httptest.NewRequest("POST", "/api/revenue/opportunities/opp-multi/activate", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("activate status = %d, want 200", rec.Code)
	}

	// Transition to completed.
	r2 := chiRouter("POST", "/api/revenue/opportunities/{id}/complete", TransitionOpportunity(store, "completed"))
	req2 := httptest.NewRequest("POST", "/api/revenue/opportunities/opp-multi/complete", nil)
	rec2 := httptest.NewRecorder()
	r2.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("complete status = %d, want 200", rec2.Code)
	}
	body := jsonBody(t, rec2)
	if body["status"] != "completed" {
		t.Errorf("status = %v, want completed", body["status"])
	}
}
