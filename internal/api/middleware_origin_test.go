package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestSameOriginGuard_BlocksDriveBy encodes the CRITICAL chain this guard exists to break: APIKeyAuth
// authorizes ANY loopback RemoteAddr when no API key is set (the out-of-the-box state), and a fetch()
// from a page on any website originates from the operator's browser, so it IS loopback and IS
// authorized. That let a remote page POST plugin-install-from-url and execute it. CORS cannot stop it
// (a disallowed origin still reaches the handler; only the response read is blocked), so the guard must
// REFUSE the request. Non-browser clients (no Origin), the daemon's own loopback UI, and origins the
// operator EXPLICITLY allowlisted must still pass.
func TestSameOriginGuard_BlocksDriveBy(t *testing.T) {
	cases := []struct {
		name       string
		configured []string
		origin     string
		wantReach  bool
	}{
		{"remote page drive-by is refused", nil, "https://evil.com", false},
		{"remote page on odd port is refused", nil, "https://attacker.example:8443", false},
		{"malformed Origin is refused", nil, "notaurl", false},
		{"no Origin (CLI/curl/MCP) passes", nil, "", true},
		{"daemon's own loopback UI passes", nil, "http://127.0.0.1:18789", true},
		{"localhost dev UI on another port passes", nil, "http://localhost:5173", true},
		{"ipv6 loopback passes", nil, "http://[::1]:18789", true},
		{"operator-allowlisted remote origin passes", []string{"http://example.com"}, "http://example.com", true},
		{"non-allowlisted origin still refused when a list is set", []string{"http://example.com"}, "https://evil.com", false},
		{"explicit wildcard is the operator's deliberate choice", []string{"*"}, "https://evil.com", true},
	}
	for _, c := range cases {
		reached := false
		h := SameOriginGuard(c.configured)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reached = true
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodPost, "/api/plugins/catalog/install", nil)
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if reached != c.wantReach {
			t.Errorf("%s: handler reached = %v, want %v (status %d)", c.name, reached, c.wantReach, rec.Code)
		}
		if !c.wantReach && rec.Code != http.StatusForbidden {
			t.Errorf("%s: status = %d, want 403", c.name, rec.Code)
		}
	}
}
