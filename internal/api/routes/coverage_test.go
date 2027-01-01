package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/browser"
	"roboticus/internal/core"
)

// =============================================================================
// Browser routes
// =============================================================================

type fakeBrowserRuntime struct {
	status       browser.BackendStatus
	startErr     error
	stopErr      error
	actionResult browser.ActionResult
	action       *browser.BrowserAction
}

func (f *fakeBrowserRuntime) Status() browser.BackendStatus {
	return f.status
}

func (f *fakeBrowserRuntime) Start() error {
	return f.startErr
}

func (f *fakeBrowserRuntime) Stop() error {
	return f.stopErr
}

func (f *fakeBrowserRuntime) Execute(_ context.Context, action *browser.BrowserAction) browser.ActionResult {
	f.action = action
	return f.actionResult
}

func TestBrowserStatus(t *testing.T) {
	b := browser.NewBrowser(browser.BrowserConfig{})
	handler := BrowserStatus(b)
	req := httptest.NewRequest("GET", "/api/browser/status", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if _, ok := body["running"]; !ok {
		t.Error("expected running field")
	}
	if _, ok := body["cdp_port"]; !ok {
		t.Error("expected cdp_port field")
	}
}

func TestBrowserRoutesUseRuntimeFacade(t *testing.T) {
	runtime := &fakeBrowserRuntime{
		status: browser.BackendStatus{
			Backend:     browser.BackendCarbonyl,
			Available:   false,
			LastFailure: "browser backend unavailable: Carbonyl adapter is not verified for the shared action contract",
		},
		actionResult: browser.ActionResult{
			Action:  browser.ActionReadPage,
			Success: false,
			Error:   "browser backend unavailable: Carbonyl adapter is not verified for the shared action contract",
		},
	}

	statusRec := httptest.NewRecorder()
	BrowserStatus(runtime).ServeHTTP(statusRec, httptest.NewRequest("GET", "/api/browser/status", nil))
	if statusRec.Code != http.StatusOK {
		t.Fatalf("status code = %d", statusRec.Code)
	}
	statusBody := jsonBody(t, statusRec)
	if statusBody["backend"] != browser.BackendCarbonyl {
		t.Fatalf("backend = %v, want carbonyl", statusBody["backend"])
	}
	if statusBody["last_failure"] == "" {
		t.Fatal("expected backend failure to remain visible")
	}

	actionRec := httptest.NewRecorder()
	BrowserAction(runtime).ServeHTTP(actionRec, httptest.NewRequest("POST", "/api/browser/action",
		strings.NewReader(`{"action":"read_page"}`)))
	if actionRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("action status = %d, want 422", actionRec.Code)
	}
	if runtime.action == nil || runtime.action.Kind != browser.ActionReadPage {
		t.Fatalf("action = %#v, want read_page through runtime facade", runtime.action)
	}
}

func TestBrowserStart_NoChromium(t *testing.T) {
	b := browser.NewBrowser(browser.BrowserConfig{ExecutablePath: "/nonexistent/chromium"})
	handler := BrowserStart(b)
	req := httptest.NewRequest("POST", "/api/browser/start", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestBrowserStop_NotRunning(t *testing.T) {
	b := browser.NewBrowser(browser.BrowserConfig{})
	handler := BrowserStop(b)
	req := httptest.NewRequest("POST", "/api/browser/stop", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Stop on a non-running browser is either a no-op or error; just verify no panic.
	if rec.Code != http.StatusOK && rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 200 or 500", rec.Code)
	}
}

func TestBrowserAction_InvalidJSON(t *testing.T) {
	b := browser.NewBrowser(browser.BrowserConfig{})
	handler := BrowserAction(b)
	req := httptest.NewRequest("POST", "/api/browser/action",
		strings.NewReader(`{bad`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestBrowserAction_MissingAction(t *testing.T) {
	b := browser.NewBrowser(browser.BrowserConfig{})
	handler := BrowserAction(b)
	req := httptest.NewRequest("POST", "/api/browser/action",
		strings.NewReader(`{"url":"https://example.com"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["detail"] != "action is required" {
		t.Errorf("detail = %v", body["detail"])
	}
}

func TestBrowserAction_ExecuteOnNotRunning(t *testing.T) {
	b := browser.NewBrowser(browser.BrowserConfig{})
	handler := BrowserAction(b)
	req := httptest.NewRequest("POST", "/api/browser/action",
		strings.NewReader(`{"action":"navigate","url":"https://example.com"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// Execute on a non-running browser returns a failure result (422).
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["success"] != false {
		t.Errorf("success = %v, want false", body["success"])
	}
}

func coverageTestConfig() *core.Config {
	cfg := core.DefaultConfig()
	return &cfg
}
