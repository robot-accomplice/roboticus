// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

func TestNewServer_RuntimeDeviceEndpoints(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO discovered_agents (id, did, agent_card_json, endpoint_url)
		 VALUES ('test-agent', 'did:example:test', '{}', 'https://agent.example.com')`); err != nil {
		t.Fatalf("seed discovered_agents: %v", err)
	}
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	getEndpoints := []string{
		"/api/runtime/discovery",
		"/api/runtime/devices",
	}
	for _, ep := range getEndpoints {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+ep, nil)
		req.Header.Set("x-api-key", "key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("GET %s: %v", ep, err)
			continue
		}
		func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			t.Errorf("GET %s: route not found (status %d)", ep, resp.StatusCode)
		}
	}

	postReqs := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/runtime/discovery/test-agent/verify", ""},
		{http.MethodPost, "/api/runtime/devices/pair", `{"device_id":"dev-1","public_key_hex":"0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20","device_name":"Phone"}`},
		{http.MethodPost, "/api/runtime/devices/dev-1/verify", ""},
		{http.MethodDelete, "/api/runtime/devices/dev-1", ""},
	}

	for _, tc := range postReqs {
		req, _ := http.NewRequest(tc.method, ts.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("x-api-key", "key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("%s %s: %v", tc.method, tc.path, err)
			continue
		}
		func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			t.Errorf("%s %s: route not found (status %d)", tc.method, tc.path, resp.StatusCode)
		}
	}
}

func TestNewServer_WorkspaceTaskEndpoints(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	endpoints := []string{
		"/api/workspace/tasks",
		"/api/admin/task-events",
	}
	for _, ep := range endpoints {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+ep, nil)
		req.Header.Set("x-api-key", "key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("GET %s: %v", ep, err)
			continue
		}
		func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			t.Errorf("GET %s: route not found (status %d)", ep, resp.StatusCode)
		}
	}
}

func TestNewServer_MemoryEndpoints(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	endpoints := []string{
		"/api/memory/working",
		"/api/memory/episodic",
		"/api/memory/semantic",
		"/api/memory/semantic/categories",
		"/api/memory/health",
		"/api/memory/search?q=test",
	}

	for _, ep := range endpoints {
		req, _ := http.NewRequest("GET", ts.URL+ep, nil)
		req.Header.Set("x-api-key", "key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("GET %s: %v", ep, err)
			continue
		}
		func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			t.Errorf("GET %s: route not found (status %d)", ep, resp.StatusCode)
		}
	}

	postEndpoints := []string{
		"/api/memory/consolidate",
	}

	for _, ep := range postEndpoints {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+ep, nil)
		req.Header.Set("x-api-key", "key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("POST %s: %v", ep, err)
			continue
		}
		func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
			t.Errorf("POST %s: route not found (status %d)", ep, resp.StatusCode)
		}
	}
}

func TestNewServer_WebSocketRouteExists(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	// A plain GET to /ws without upgrade should fail with a websocket error, not 404.
	req, _ := http.NewRequest("GET", ts.URL+"/ws", nil)
	req.Header.Set("x-api-key", "key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /ws: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// Should not be 404 (route exists), but will fail because it's not a WS upgrade.
	if resp.StatusCode == http.StatusNotFound {
		t.Error("/ws route should exist")
	}
}

func TestNewServer_RateLimitWired(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	state.Config.RateLimit.Enabled = true
	state.Config.RateLimit.RequestsPerWindow = 3
	state.Config.RateLimit.WindowSeconds = 60
	cfg := DefaultServerConfig()

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	// Make requests until rate limited.
	var lastStatus int
	for i := 0; i < 5; i++ {
		resp, err := http.Get(ts.URL + "/api/health")
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		func() { _ = resp.Body.Close() }()
		lastStatus = resp.StatusCode
	}
	if lastStatus != http.StatusTooManyRequests {
		t.Errorf("expected 429 after exceeding rate limit, got %d", lastStatus)
	}
}

func TestNewServer_SkillsEndpoints(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.URL+"/api/skills", nil)
	req.Header.Set("x-api-key", "key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		t.Error("/api/skills route should exist")
	}
}

func TestNewServer_TracesEndpoints(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.URL+"/api/traces", nil)
	req.Header.Set("x-api-key", "key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		t.Error("/api/traces route should exist")
	}
}

func TestNewServer_CronEndpoints(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.URL+"/api/cron/jobs", nil)
	req.Header.Set("x-api-key", "key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		t.Error("/api/cron/jobs route should exist")
	}
}

func TestNewServer_NoApprovals(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	// Approvals is nil by default.
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	// /api/approvals should not exist when Approvals is nil.
	req, _ := http.NewRequest("GET", ts.URL+"/api/approvals", nil)
	req.Header.Set("x-api-key", "key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("/api/approvals with nil service should be 404/405, got %d", resp.StatusCode)
	}
}

func TestNewServer_NoBrowser(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	// Browser is nil by default.
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	// /api/browser/status is ALWAYS registered and nil-safe (#15): with no browser
	// runtime it reports a clear disabled status (200), not a 404 the dashboard can't
	// distinguish from a broken endpoint.
	req, _ := http.NewRequest("GET", ts.URL+"/api/browser/status", nil)
	req.Header.Set("x-api-key", "key")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/api/browser/status with nil browser should be 200 disabled (#15), got %d", resp.StatusCode)
	}
	if !strings.Contains(string(body), "disabled") {
		t.Errorf("/api/browser/status with nil browser should report disabled, got %s", string(body))
	}
}

func TestNewServer_BodyLimitWired(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()
	cfg.APIKey = "key"

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	// Send a body larger than 1MB to an endpoint that reads the body.
	bigBody := strings.NewReader(strings.Repeat("x", 2<<20)) // 2MB
	req, _ := http.NewRequest("POST", ts.URL+"/api/agent/message", bigBody)
	req.Header.Set("x-api-key", "key")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	_ = resp.Body.Close()
	// The request should fail somehow due to body limit.
	// It may be 400, 413, or 500 depending on how the handler reads the body.
	if resp.StatusCode == http.StatusOK {
		t.Error("oversized body should not succeed")
	}
}

func TestNewServer_PrefixedAndUnprefixedHealth(t *testing.T) {
	store := testutil.TempStore(t)
	state := minimalAppState(t, store)
	cfg := DefaultServerConfig()

	srv := NewServer(context.Background(), cfg, state)
	ts := httptest.NewServer(srv.Handler)
	defer ts.Close()

	// Both /health and /api/health should return the same structure.
	for _, path := range []string{"/health", "/api/health"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		var result map[string]any
		if err := json.Unmarshal(body, &result); err != nil {
			t.Errorf("%s: invalid JSON: %v", path, err)
			continue
		}
		if _, ok := result["status"]; !ok {
			t.Errorf("%s: response missing 'status' field", path)
		}
	}
}
