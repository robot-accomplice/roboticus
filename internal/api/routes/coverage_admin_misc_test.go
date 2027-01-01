// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/themestate"
	"roboticus/internal/testutil"
)

// =============================================================================
// Stats: GetCapacity, GetEscalationStats, GetRoutingDiagnostics
// =============================================================================

func TestGetCapacity_NilService(t *testing.T) {
	handler := GetCapacity(nil)
	req := httptest.NewRequest("GET", "/api/stats/capacity", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	providers := body["providers"].(map[string]any)
	if len(providers) != 0 {
		t.Errorf("expected empty providers, got %d", len(providers))
	}
}

func TestGetEscalationStats_NilService(t *testing.T) {
	handler := GetEscalationStats(nil)
	req := httptest.NewRequest("GET", "/api/stats/escalation", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestGetRoutingDiagnostics(t *testing.T) {
	cfg := coverageTestConfig()
	store := testutil.TempStore(t)
	handler := GetRoutingDiagnostics(store, cfg, nil)
	req := httptest.NewRequest("GET", "/api/stats/routing", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	config := body["config"].(map[string]any)
	if _, ok := config["routing_mode"]; !ok {
		t.Error("expected routing_mode in config")
	}
	if _, ok := config["policy"]; !ok {
		t.Error("expected policy in config")
	}
	if _, ok := config["persisted_policy"]; !ok {
		t.Error("expected persisted_policy in config")
	}
	if _, ok := config["effective_policy"]; !ok {
		t.Error("expected effective_policy in config")
	}
	if _, ok := config["role_eligibility"]; !ok {
		t.Error("expected role_eligibility in config")
	}
	if _, ok := config["effective_targets"]; !ok {
		t.Error("expected effective_targets in config")
	}
}

// =============================================================================
// Themes: edge cases
// =============================================================================

func TestSetActiveTheme_EmptyThemeID(t *testing.T) {
	store := testutil.TempStore(t)
	handler := SetActiveTheme(store)
	req := httptest.NewRequest("PUT", "/api/themes/active",
		strings.NewReader(`{"theme_id":""}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestSetActiveTheme_InvalidJSONBody(t *testing.T) {
	store := testutil.TempStore(t)
	handler := SetActiveTheme(store)
	req := httptest.NewRequest("PUT", "/api/themes/active",
		strings.NewReader(`{bad`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestGetActiveTheme_DefaultWhenEmpty(t *testing.T) {
	store := testutil.TempStore(t)
	handler := GetActiveTheme(store)
	req := httptest.NewRequest("GET", "/api/themes/active", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["id"] != themestate.DefaultThemeID {
		t.Errorf("id = %v, want %s", body["id"], themestate.DefaultThemeID)
	}
}

// =============================================================================
// Channel test route
// =============================================================================

func TestTestChannel_AllPlatforms(t *testing.T) {
	cfg := coverageTestConfig()
	r := chiRouter("GET", "/api/channels/{name}/test", TestChannel(cfg, nil))

	for _, platform := range []string{"telegram", "whatsapp", "discord", "signal", "email", "matrix"} {
		req := httptest.NewRequest("GET", "/api/channels/"+platform+"/test", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("platform %s: status = %d, want 200", platform, rec.Code)
		}
	}
}

func TestTestChannel_UnknownPlatform(t *testing.T) {
	cfg := coverageTestConfig()
	r := chiRouter("GET", "/api/channels/{name}/test", TestChannel(cfg, nil))
	req := httptest.NewRequest("GET", "/api/channels/unknown/test", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// =============================================================================
// Provider key routes
// =============================================================================

func TestSetProviderKey_NilKeystore(t *testing.T) {
	r := chiRouter("POST", "/api/providers/{provider}/key", SetProviderKey(nil))
	req := httptest.NewRequest("POST", "/api/providers/openai/key",
		strings.NewReader(`{"key":"sk-test"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestSetProviderKey_InvalidJSON(t *testing.T) {
	r := chiRouter("POST", "/api/providers/{provider}/key", SetProviderKey(nil))
	req := httptest.NewRequest("POST", "/api/providers/openai/key",
		strings.NewReader(`{bad`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestSetProviderKey_EmptyKey(t *testing.T) {
	r := chiRouter("POST", "/api/providers/{provider}/key", SetProviderKey(nil))
	req := httptest.NewRequest("POST", "/api/providers/openai/key",
		strings.NewReader(`{"key":""}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// =============================================================================
// Session detail routes (new coverage)
// =============================================================================

func TestGetSessionFeedback_NoFeedback(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(bgCtx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s-fb', 'agent1', 'test')`)

	r := chiRouter("GET", "/api/sessions/{id}/feedback", GetSessionFeedback(store))
	req := httptest.NewRequest("GET", "/api/sessions/s-fb/feedback", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	feedback := body["feedback"].([]any)
	if len(feedback) != 0 {
		t.Errorf("expected 0 feedback, got %d", len(feedback))
	}
}
