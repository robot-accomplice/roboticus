package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"kopos/internal/core"
	"kopos/testutil"
)

// ─── Runtime Surfaces & Devices (static handlers) ───

func TestGetRuntimeSurfaces(t *testing.T) {
	handler := GetRuntimeSurfaces()
	req := httptest.NewRequest("GET", "/api/runtime/surfaces", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	surfaces, ok := body["surfaces"].([]any)
	if !ok {
		t.Fatal("surfaces is not an array")
	}
	if len(surfaces) == 0 {
		t.Error("expected non-empty surfaces list")
	}
	// Verify first surface has expected fields.
	first := surfaces[0].(map[string]any)
	if first["name"] == nil || first["description"] == nil {
		t.Error("surface missing name or description")
	}
}

func TestGetRuntimeDevices(t *testing.T) {
	store := testutil.TempStore(t)
	handler := GetRuntimeDevices(store)
	req := httptest.NewRequest("GET", "/api/runtime/devices", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	devices, ok := body["devices"].([]any)
	if !ok {
		t.Fatal("devices is not an array")
	}
	if len(devices) != 0 {
		t.Errorf("expected empty devices, got %d", len(devices))
	}
}

// ─── Runtime Discovery ───

func TestGetRuntimeDiscovery_Empty(t *testing.T) {
	store := testutil.TempStore(t)
	handler := GetRuntimeDiscovery(store)
	req := httptest.NewRequest("GET", "/api/runtime/discovery", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	agents := body["agents"].([]any)
	if len(agents) != 0 {
		t.Errorf("expected 0 agents, got %d", len(agents))
	}
}

func TestGetRuntimeDiscovery_WithData(t *testing.T) {
	store := testutil.TempStore(t)
	_, err := store.ExecContext(bgCtx,
		`INSERT INTO discovered_agents (id, did, agent_card_json, capabilities, endpoint_url, trust_score, created_at)
		 VALUES ('da1', 'did:example:123', '{"name":"test-agent"}', 'chat,tool-use', 'https://agent.example.com', 0.8, datetime('now'))`)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}

	handler := GetRuntimeDiscovery(store)
	req := httptest.NewRequest("GET", "/api/runtime/discovery", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	agents := body["agents"].([]any)
	if len(agents) != 1 {
		t.Fatalf("expected 1 agent, got %d", len(agents))
	}
	agent := agents[0].(map[string]any)
	if agent["did"] != "did:example:123" {
		t.Errorf("did = %v", agent["did"])
	}
	if agent["endpoint_url"] != "https://agent.example.com" {
		t.Errorf("endpoint_url = %v", agent["endpoint_url"])
	}
	if agent["trust_score"].(float64) != 0.8 {
		t.Errorf("trust_score = %v", agent["trust_score"])
	}
	if agent["agent_card"] == nil {
		t.Error("expected parsed agent_card")
	}
}

func TestRegisterDiscoveredAgent_Success(t *testing.T) {
	store := testutil.TempStore(t)
	handler := RegisterDiscoveredAgent(store)
	req := httptest.NewRequest("POST", "/api/runtime/discovery",
		strings.NewReader(`{"did":"did:example:456","endpoint_url":"https://a.example.com","agent_card":{"name":"a"},"capabilities":"chat","trust_score":0.9}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["did"] != "did:example:456" {
		t.Errorf("did = %v", body["did"])
	}
	if body["id"] == nil || body["id"] == "" {
		t.Error("expected non-empty id")
	}
}

func TestRegisterDiscoveredAgent_DefaultTrustScore(t *testing.T) {
	store := testutil.TempStore(t)
	handler := RegisterDiscoveredAgent(store)
	req := httptest.NewRequest("POST", "/api/runtime/discovery",
		strings.NewReader(`{"did":"did:example:789","endpoint_url":"https://b.example.com","agent_card":{}}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}

	// Verify default trust_score of 0.5 was applied.
	listRec := httptest.NewRecorder()
	GetRuntimeDiscovery(store).ServeHTTP(listRec, httptest.NewRequest("GET", "/", nil))
	body := jsonBody(t, listRec)
	agents := body["agents"].([]any)
	if len(agents) != 1 {
		t.Fatalf("expected 1 agent, got %d", len(agents))
	}
	if agents[0].(map[string]any)["trust_score"].(float64) != 0.5 {
		t.Errorf("trust_score = %v, want 0.5", agents[0].(map[string]any)["trust_score"])
	}
}

func TestVerifyDiscoveredAgent(t *testing.T) {
	store := testutil.TempStore(t)
	_, err := store.ExecContext(bgCtx,
		`INSERT INTO discovered_agents (id, did, agent_card_json, endpoint_url)
		 VALUES ('da-verify', 'did:example:verify', '{}', 'https://agent.example.com')`)
	if err != nil {
		t.Fatalf("seed discovered_agents: %v", err)
	}

	router := chi.NewRouter()
	router.Post("/api/runtime/discovery/{id}/verify", VerifyDiscoveredAgent(store))

	req := httptest.NewRequest(http.MethodPost, "/api/runtime/discovery/da-verify/verify", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestRegisterDiscoveredAgent_MissingRequired(t *testing.T) {
	store := testutil.TempStore(t)
	handler := RegisterDiscoveredAgent(store)

	// Missing did.
	req := httptest.NewRequest("POST", "/api/runtime/discovery",
		strings.NewReader(`{"endpoint_url":"https://a.example.com"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	// Missing endpoint_url.
	req = httptest.NewRequest("POST", "/api/runtime/discovery",
		strings.NewReader(`{"did":"did:example:999"}`))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for missing endpoint_url", rec.Code)
	}
}

func TestRegisterDiscoveredAgent_InvalidJSON(t *testing.T) {
	store := testutil.TempStore(t)
	handler := RegisterDiscoveredAgent(store)
	req := httptest.NewRequest("POST", "/api/runtime/discovery",
		strings.NewReader(`not json`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestRuntimeDeviceLifecycle(t *testing.T) {
	store := testutil.TempStore(t)
	router := chi.NewRouter()
	router.Get("/api/runtime/devices", GetRuntimeDevices(store))
	router.Post("/api/runtime/devices/pair", PairRuntimeDevice(store))
	router.Post("/api/runtime/devices/{id}/verify", VerifyPairedDevice(store))
	router.Delete("/api/runtime/devices/{id}", UnpairDevice(store))

	pairReq := httptest.NewRequest(http.MethodPost, "/api/runtime/devices/pair",
		strings.NewReader(`{"device_id":"device-1","public_key_hex":"abcd1234","device_name":"Phone"}`))
	pairRec := httptest.NewRecorder()
	router.ServeHTTP(pairRec, pairReq)
	if pairRec.Code != http.StatusOK {
		t.Fatalf("pair status = %d, want 200", pairRec.Code)
	}

	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/runtime/devices", nil))
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", listRec.Code)
	}
	body := jsonBody(t, listRec)
	devices := body["devices"].([]any)
	if len(devices) != 1 {
		t.Fatalf("devices len = %d, want 1", len(devices))
	}
	if devices[0].(map[string]any)["state"] != "pending" {
		t.Fatalf("initial state = %v, want pending", devices[0].(map[string]any)["state"])
	}

	verifyRec := httptest.NewRecorder()
	router.ServeHTTP(verifyRec, httptest.NewRequest(http.MethodPost, "/api/runtime/devices/device-1/verify", nil))
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("verify status = %d, want 200", verifyRec.Code)
	}

	listRec = httptest.NewRecorder()
	router.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/runtime/devices", nil))
	body = jsonBody(t, listRec)
	devices = body["devices"].([]any)
	if devices[0].(map[string]any)["state"] != "verified" {
		t.Fatalf("verified state = %v, want verified", devices[0].(map[string]any)["state"])
	}

	deleteRec := httptest.NewRecorder()
	router.ServeHTTP(deleteRec, httptest.NewRequest(http.MethodDelete, "/api/runtime/devices/device-1", nil))
	if deleteRec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want 200", deleteRec.Code)
	}
}

// ─── Helpers ───

func defaultTestConfig() *core.Config {
	cfg := core.DefaultConfig()
	return &cfg
}

// A registering agent must not set its own trust. Rust takes no trust_score on registration and stores
// the schema default, so a self-reported score (in range, out of range, or on a re-register) is ignored.
func TestRegisterDiscoveredAgent_IgnoresSelfReportedTrustScore(t *testing.T) {
	store := testutil.TempStore(t)
	handler := RegisterDiscoveredAgent(store)
	for _, score := range []string{"1.0", "5", "-1", "0.9"} {
		req := httptest.NewRequest("POST", "/api/runtime/discovery",
			strings.NewReader(`{"did":"did:example:self","endpoint_url":"https://s.example.com","agent_card":{},"trust_score":`+score+`}`))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("trust_score %s: status = %d, want 201", score, rec.Code)
		}
		var got float64
		if err := store.QueryRowContext(bgCtx,
			`SELECT trust_score FROM discovered_agents WHERE did = 'did:example:self'`).Scan(&got); err != nil {
			t.Fatalf("read trust_score: %v", err)
		}
		if got != 0.5 {
			t.Errorf("self-reported trust_score %s stored %v, want the default 0.5", score, got)
		}
	}
}
