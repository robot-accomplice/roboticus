// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/wallet/wallettest"
	"roboticus/internal/testutil"
)

func TestListServiceRequests_QueryError(t *testing.T) {
	store := testutil.TempStore(t)
	handler := ListServiceRequests(store)
	req := httptest.NewRequest("GET", "/api/revenue/service-requests", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Handler queries requester_id, amount_usd which don't exist in schema
	// (real columns: requester, quoted_amount).
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (repo handles gracefully)", rec.Code)
	}
}

// --- GetServiceRequest ---

func TestGetServiceRequest_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	r := chiRouter("GET", "/api/revenue/service-requests/{id}", GetServiceRequest(store))
	req := httptest.NewRequest("GET", "/api/revenue/service-requests/nonexistent", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestGetServiceRequest_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO service_requests
		 (id, service_id, requester, parameters_json, status, quoted_amount, currency, recipient, quote_expires_at, created_at)
		 VALUES ('sr-get1', 'svc1', 'user1', '{}', 'quoted', 99.0, 'USDC', 'wallet1', datetime('now', '+1 day'), datetime('now'))`)

	r := chiRouter("GET", "/api/revenue/service-requests/{id}", GetServiceRequest(store))
	req := httptest.NewRequest("GET", "/api/revenue/service-requests/sr-get1", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	// Schema-aligned repo should return 200 with the service request.
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
}

// --- CreateServiceQuote ---

func TestCreateServiceQuote_InvalidJSON(t *testing.T) {
	store := testutil.TempStore(t)
	handler := CreateServiceQuote(store)
	req := httptest.NewRequest("POST", "/api/revenue/service-requests",
		strings.NewReader(`not json`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestCreateServiceQuote_Success(t *testing.T) {
	store := testutil.TempStore(t)
	// A quote is payable only to the agent's own wallet, so one must exist.
	if _, err := store.ExecContext(bgCtx, `INSERT INTO identity (key, value) VALUES ('wallet_address', 'wallet1')`); err != nil {
		t.Fatalf("seed wallet: %v", err)
	}
	handler := CreateServiceQuote(store)
	req := httptest.NewRequest("POST", "/api/revenue/service-requests",
		strings.NewReader(`{"service_id":"geopolitical-sitrep-verified","requester_id":"user1"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Schema-aligned repo should successfully create the request.
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body = %s", rec.Code, rec.Body.String())
	}
}

// --- TransitionServiceRequest ---
// This handler only does UPDATE ... SET status = ? WHERE id = ?
// which uses columns that exist. It should work.

func TestTransitionServiceRequest_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO service_requests
		 (id, service_id, requester, parameters_json, status, quoted_amount, recipient, quote_expires_at, created_at)
		 VALUES ('sr-trans1', 'svc1', 'user1', '{}', 'pending', 50.0, 'wallet1', datetime('now', '+1 day'), datetime('now'))`)

	// pending -> in_progress is a legal edge that needs no payment proof.
	r := chiRouter("POST", "/api/revenue/service-requests/{id}/start", TransitionServiceRequest(store, "in_progress"))
	req := httptest.NewRequest("POST", "/api/revenue/service-requests/sr-trans1/start", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["id"] != "sr-trans1" {
		t.Errorf("id = %v, want sr-trans1", body["id"])
	}
	if body["status"] != "in_progress" {
		t.Errorf("status = %v, want in_progress", body["status"])
	}
}

func TestTransitionServiceRequest_NotFound(t *testing.T) {
	store := testutil.TempStore(t)

	r := chiRouter("POST", "/api/revenue/service-requests/{id}/verify", TransitionServiceRequest(store, "payment_verified"))
	req := httptest.NewRequest("POST", "/api/revenue/service-requests/nonexistent/verify", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// --- VerifyServicePayment / FulfillServiceRequest / FailServiceRequest ---
// These are wrappers around TransitionServiceRequest with specific target statuses.

func TestVerifyServicePayment(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO service_requests
		 (id, service_id, requester, parameters_json, status, quoted_amount, recipient, quote_expires_at, created_at)
		 VALUES ('sr-verify1', 'svc1', 'user1', '{}', 'quoted', 50.0, ?, datetime('now', '+1 day'), datetime('now'))`, wallettest.FakePayee)

	cfg := wallettest.FakeUSDCChainConfig(t, 50_000_000)
	r := chiRouter("POST", "/api/revenue/service-requests/{id}/verify-payment", VerifyServicePayment(store, cfg))
	req := httptest.NewRequest("POST", "/api/revenue/service-requests/sr-verify1/verify-payment",
		strings.NewReader(`{"tx_hash":"0x`+strings.Repeat("ab", 32)+`","amount_usdc":50.0,"recipient":"`+wallettest.FakePayee+`"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "payment_verified" {
		t.Errorf("status = %v, want payment_verified", body["status"])
	}
}

func TestFulfillServiceRequest(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO service_requests
		 (id, service_id, requester, parameters_json, status, quoted_amount, recipient, quote_expires_at, payment_verified_at, created_at)
		 VALUES ('sr-fulfill1', 'svc1', 'user1', '{}', 'payment_verified', 50.0, 'wallet1', datetime('now', '+1 day'), datetime('now'), datetime('now'))`)

	r := chiRouter("POST", "/api/revenue/service-requests/{id}/fulfill", FulfillServiceRequest(store))
	req := httptest.NewRequest("POST", "/api/revenue/service-requests/sr-fulfill1/fulfill", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "fulfilled" {
		t.Errorf("status = %v, want fulfilled", body["status"])
	}
}

func TestFailServiceRequest(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO service_requests
		 (id, service_id, requester, parameters_json, status, quoted_amount, recipient, quote_expires_at, created_at)
		 VALUES ('sr-fail1', 'svc1', 'user1', '{}', 'quoted', 50.0, 'wallet1', datetime('now', '+1 day'), datetime('now'))`)

	r := chiRouter("POST", "/api/revenue/service-requests/{id}/fail", FailServiceRequest(store))
	req := httptest.NewRequest("POST", "/api/revenue/service-requests/sr-fail1/fail",
		strings.NewReader(`{"reason":"requester cancelled"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "failed" {
		t.Errorf("status = %v, want failed", body["status"])
	}
}

// --- RecordOpportunityFeedback ---
// The revenue_feedback table columns match the handler SQL, so this works.

func TestRecordOpportunityFeedback_Success(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO revenue_opportunities
		 (id, source, strategy, payload_json, expected_revenue_usdc, status, created_at)
		 VALUES ('opp-fb1', 'api', 'bounty', '{}', 50.0, 'active', datetime('now'))`)

	r := chiRouter("POST", "/api/revenue/opportunities/{id}/feedback", RecordOpportunityFeedback(store))
	req := httptest.NewRequest("POST", "/api/revenue/opportunities/opp-fb1/feedback",
		strings.NewReader(`{"strategy":"bounty","grade":0.9,"source":"manual","comment":"looks good"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["opportunity_id"] != "opp-fb1" {
		t.Errorf("opportunity_id = %v, want opp-fb1", body["opportunity_id"])
	}
	if body["id"] == nil || body["id"] == "" {
		t.Error("expected non-empty feedback id")
	}
}

func TestRecordOpportunityFeedback_DefaultsStrategyAndSource(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx,
		`INSERT INTO revenue_opportunities
		 (id, source, strategy, payload_json, expected_revenue_usdc, status, created_at)
		 VALUES ('opp-fb2', 'api', 'bounty', '{}', 50.0, 'active', datetime('now'))`)

	r := chiRouter("POST", "/api/revenue/opportunities/{id}/feedback", RecordOpportunityFeedback(store))
	// Send only grade and comment; strategy defaults to "unknown", source to "api".
	req := httptest.NewRequest("POST", "/api/revenue/opportunities/opp-fb2/feedback",
		strings.NewReader(`{"grade":0.5,"comment":"okay"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
}

func TestRecordOpportunityFeedback_InvalidJSON(t *testing.T) {
	store := testutil.TempStore(t)

	r := chiRouter("POST", "/api/revenue/opportunities/{id}/feedback", RecordOpportunityFeedback(store))
	req := httptest.NewRequest("POST", "/api/revenue/opportunities/opp-x/feedback",
		strings.NewReader(`{broken`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// --- IntakeMicroBounty ---

func TestIntakeMicroBounty_InvalidJSON(t *testing.T) {
	store := testutil.TempStore(t)
	handler := IntakeMicroBounty(store)
	req := httptest.NewRequest("POST", "/api/revenue/micro-bounties",
		strings.NewReader(`nope`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestIntakeMicroBounty_SchemaError(t *testing.T) {
	store := testutil.TempStore(t)
	handler := IntakeMicroBounty(store)
	req := httptest.NewRequest("POST", "/api/revenue/micro-bounties",
		strings.NewReader(`{"source":"scan","score":0.7,"estimated_value_usd":25.0}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Handler inserts into columns (score, estimated_value_usd) that don't exist.
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 200 (repo handles gracefully)", rec.Code)
	}
}

// --- IntakeOracleFeed ---

func TestIntakeOracleFeed_InvalidJSON(t *testing.T) {
	store := testutil.TempStore(t)
	handler := IntakeOracleFeed(store)
	req := httptest.NewRequest("POST", "/api/revenue/oracle-feeds",
		strings.NewReader(`!!!`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestIntakeOracleFeed_SchemaError(t *testing.T) {
	store := testutil.TempStore(t)
	handler := IntakeOracleFeed(store)
	req := httptest.NewRequest("POST", "/api/revenue/oracle-feeds",
		strings.NewReader(`{"source":"external","score":0.65,"estimated_value_usd":200.0}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Handler inserts into columns (score, estimated_value_usd) that don't exist.
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 200 (repo handles gracefully)", rec.Code)
	}
}
