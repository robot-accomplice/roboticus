package routes

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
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
	handler := GetRuntimeDevices(store, nil)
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
	// GET must never create a cleartext device_private_key at rest (KOP-182).
	var privCount int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM identity WHERE key = 'device_private_key'`).Scan(&privCount); err != nil {
		t.Fatalf("query identity: %v", err)
	}
	if privCount != 0 {
		t.Fatalf("GET /api/runtime/devices wrote %d cleartext device_private_key rows", privCount)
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
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "ks.enc"),
		Passphrase: "test-passphrase-kop182",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	router := chi.NewRouter()
	router.Get("/api/runtime/devices", GetRuntimeDevices(store, ks))
	router.Post("/api/runtime/devices/pair", PairRuntimeDevice(store, ks))
	router.Post("/api/runtime/devices/{id}/verify", VerifyPairedDevice(store))
	router.Delete("/api/runtime/devices/{id}", UnpairDevice(store))

	// Invalid public_key_hex must be rejected with 400.
	badPairRec := httptest.NewRecorder()
	router.ServeHTTP(badPairRec, httptest.NewRequest(http.MethodPost, "/api/runtime/devices/pair",
		strings.NewReader(`{"device_id":"device-bad","public_key_hex":"abcd1234","device_name":"Phone"}`)))
	if badPairRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid pubkey pair status = %d, want 400", badPairRec.Code)
	}

	// Valid Ed25519 keypair.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pubHex := hex.EncodeToString(pub)

	pairReq := httptest.NewRequest(http.MethodPost, "/api/runtime/devices/pair",
		strings.NewReader(fmt.Sprintf(`{"device_id":"device-1","public_key_hex":"%s","device_name":"Phone"}`, pubHex)))
	pairRec := httptest.NewRecorder()
	router.ServeHTTP(pairRec, pairReq)
	if pairRec.Code != http.StatusOK {
		t.Fatalf("pair status = %d, want 200 (body=%s)", pairRec.Code, pairRec.Body.String())
	}
	pairBody := jsonBody(t, pairRec)
	challenge, _ := pairBody["challenge"].(string)
	if len(challenge) != 64 {
		t.Fatalf("expected 64-hex challenge nonce, got %q", challenge)
	}

	// Daemon private key must live in the encrypted keystore, NEVER in SQLite identity.
	if storedPriv, err := ks.Get(db.DeviceIdentityPrivateKeySecret); err != nil || storedPriv == "" {
		t.Fatalf("expected daemon private key in keystore, got (%q, %v)", storedPriv, err)
	}
	var cleartextCount int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM identity WHERE key = 'device_private_key'`).Scan(&cleartextCount); err != nil {
		t.Fatalf("query identity: %v", err)
	}
	if cleartextCount != 0 {
		t.Fatalf("found %d cleartext device_private_key rows in SQLite identity table", cleartextCount)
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

	// Verify without signature must fail (400).
	noSigRec := httptest.NewRecorder()
	router.ServeHTTP(noSigRec, httptest.NewRequest(http.MethodPost, "/api/runtime/devices/device-1/verify", nil))
	if noSigRec.Code != http.StatusBadRequest {
		t.Fatalf("verify without signature status = %d, want 400", noSigRec.Code)
	}

	// Verify with wrong key signature must fail (403).
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	badSigHex := hex.EncodeToString(ed25519.Sign(otherPriv, []byte(challenge)))
	badSigRec := httptest.NewRecorder()
	router.ServeHTTP(badSigRec, httptest.NewRequest(http.MethodPost, "/api/runtime/devices/device-1/verify",
		strings.NewReader(fmt.Sprintf(`{"signature_hex":"%s"}`, badSigHex))))
	if badSigRec.Code != http.StatusForbidden {
		t.Fatalf("verify with forged signature status = %d, want 403", badSigRec.Code)
	}

	// Verify with valid Ed25519 signature over the issued challenge must succeed (200).
	sigHex := hex.EncodeToString(ed25519.Sign(priv, []byte(challenge)))
	verifyRec := httptest.NewRecorder()
	router.ServeHTTP(verifyRec, httptest.NewRequest(http.MethodPost, "/api/runtime/devices/device-1/verify",
		strings.NewReader(fmt.Sprintf(`{"signature_hex":"%s"}`, sigHex))))
	if verifyRec.Code != http.StatusOK {
		t.Fatalf("verify status = %d, want 200 (body=%s)", verifyRec.Code, verifyRec.Body.String())
	}

	// Replaying the same signature after verification must fail (single-use nonce cleared).
	replayRec := httptest.NewRecorder()
	router.ServeHTTP(replayRec, httptest.NewRequest(http.MethodPost, "/api/runtime/devices/device-1/verify",
		strings.NewReader(fmt.Sprintf(`{"signature_hex":"%s"}`, sigHex))))
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("replay verify status = %d, want 400", replayRec.Code)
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

func TestRuntimeDeviceIdentity_MigratesLegacyCleartextPrivateKey(t *testing.T) {
	store := testutil.TempStore(t)
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
		Path:       filepath.Join(t.TempDir(), "ks-mig.enc"),
		Passphrase: "test-passphrase-mig",
	})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	repo := db.NewRuntimeRepository(store)
	_ = repo.SetIdentity(context.Background(), "device_id", "dev-legacy")
	_ = repo.SetIdentity(context.Background(), "device_public_key", hex.EncodeToString(pub))
	_ = repo.SetIdentity(context.Background(), "device_private_key", hex.EncodeToString(priv))

	devID, _, _, ok, err := repo.ReadDeviceIdentity(context.Background(), ks)
	if err != nil || !ok || devID != "dev-legacy" {
		t.Fatalf("ReadDeviceIdentity = (%q, %v, %v), want (dev-legacy, true, nil)", devID, ok, err)
	}
	migrated, err := ks.Get(db.DeviceIdentityPrivateKeySecret)
	if err != nil || migrated != hex.EncodeToString(priv) {
		t.Fatalf("migrated keystore secret mismatch: err=%v len=%d", err, len(migrated))
	}
	var remaining int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM identity WHERE key = 'device_private_key'`).Scan(&remaining); err != nil {
		t.Fatalf("query identity: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("legacy cleartext device_private_key still present (%d rows)", remaining)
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
