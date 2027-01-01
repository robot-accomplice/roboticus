package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/browser"
)

// TestBrowserStatus_NilRuntimeReportsDisabled pins #15: with no browser runtime the
// status endpoint must report a clear disabled status (200), not vanish into a 404 or
// panic. It passes a typed-nil *browser.Browser — exactly how a disabled runtime
// (ServerState.Browser is a concrete *Browser) reaches the always-registered route.
func TestBrowserStatus_NilRuntimeReportsDisabled(t *testing.T) {
	var disabled *browser.Browser // typed-nil, as ServerState.Browser is when disabled
	r := chiRouter("GET", "/api/browser/status", BrowserStatus(disabled))
	req := httptest.NewRequest("GET", "/api/browser/status", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (disabled, not 404 or 500)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "disabled") {
		t.Errorf("body must report disabled, got %s", rec.Body.String())
	}
}
