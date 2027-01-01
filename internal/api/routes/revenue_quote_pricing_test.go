package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

const serverWallet = "0xServerWallet"

func postQuote(t *testing.T, body string) (*httptest.ResponseRecorder, func(id string) (float64, string)) {
	t.Helper()
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO identity (key, value) VALUES ('wallet_address', ?)`, serverWallet); err != nil {
		t.Fatalf("seed wallet address: %v", err)
	}
	rec := httptest.NewRecorder()
	CreateServiceQuote(store).ServeHTTP(rec,
		httptest.NewRequest("POST", "/api/revenue/service-requests", strings.NewReader(body)))
	stored := func(id string) (float64, string) {
		var amount float64
		var recipient string
		if err := store.QueryRowContext(bgCtx,
			`SELECT quoted_amount, recipient FROM service_requests WHERE id = ?`, id).Scan(&amount, &recipient); err != nil {
			t.Fatalf("read stored quote: %v", err)
		}
		return amount, recipient
	}
	return rec, stored
}

// The client must not set its own price: a caller that sends amount_usd 0.000001 would buy the
// service for nothing. The quote must carry the server catalog price.
func TestCreateServiceQuote_IgnoresClientPrice(t *testing.T) {
	rec, stored := postQuote(t,
		`{"service_id":"geopolitical-sitrep-verified","requester_id":"peer-1","amount_usd":0.000001}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body = %s", rec.Code, rec.Body.String())
	}
	id, _ := jsonBody(t, rec)["id"].(string)
	amount, _ := stored(id)
	if amount != 0.25 {
		t.Fatalf("quoted_amount = %v, want the catalog price 0.25", amount)
	}
}

// Payment must go to this agent's wallet. If the recipient is the requester, the requester "pays"
// themselves, the proof check passes, and the agent does paid work for free.
func TestCreateServiceQuote_RecipientIsServerWallet(t *testing.T) {
	rec, stored := postQuote(t,
		`{"service_id":"geopolitical-sitrep-verified","requester_id":"0xAttacker","amount_usd":0.25}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body = %s", rec.Code, rec.Body.String())
	}
	id, _ := jsonBody(t, rec)["id"].(string)
	if _, recipient := stored(id); recipient != serverWallet {
		t.Fatalf("recipient = %q, want the server wallet %q", recipient, serverWallet)
	}
}

// A service the agent does not sell has no price. Quoting it would invent one.
func TestCreateServiceQuote_RejectsUnknownService(t *testing.T) {
	rec, _ := postQuote(t, `{"service_id":"free-lunch","requester_id":"peer-1","amount_usd":1}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a service not in the catalog, body = %s", rec.Code, rec.Body.String())
	}
}

// A payment claim the guard refuses is a conflict with the request's state, not a
// server fault: the client must see 409 so it does not retry the same claim.
func TestVerifyServicePayment_RefusedProofIsConflict(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(bgCtx,
		`INSERT INTO service_requests
		 (id, service_id, requester, parameters_json, status, quoted_amount, recipient, quote_expires_at, created_at)
		 VALUES ('sr-under', 'svc1', 'user1', '{}', 'quoted', 50.0, 'wallet1', datetime('now', '+1 day'), datetime('now'))`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	r := chiRouter("POST", "/api/services/requests/{id}/payment/verify", VerifyServicePayment(store, nil))
	req := httptest.NewRequest("POST", "/api/services/requests/sr-under/payment/verify",
		strings.NewReader(`{"tx_hash":"0xunder","amount_usdc":0.01,"recipient":"wallet1"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409, body = %s", rec.Code, rec.Body.String())
	}
}
