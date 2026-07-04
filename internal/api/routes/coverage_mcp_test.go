// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/mcp"
)

// =============================================================================
// MCP routes
// =============================================================================

func TestListMCPConnections_NilManager(t *testing.T) {
	handler := ListMCPConnections(nil)
	req := httptest.NewRequest("GET", "/api/mcp/connections", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	conns := body["connections"].([]any)
	if len(conns) != 0 {
		t.Errorf("expected empty connections, got %d", len(conns))
	}
}

func TestListMCPConnections_EmptyManager(t *testing.T) {
	mgr := mcp.NewConnectionManager()
	handler := ListMCPConnections(mgr)
	req := httptest.NewRequest("GET", "/api/mcp/connections", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	conns := body["connections"].([]any)
	if len(conns) != 0 {
		t.Errorf("expected 0 connections, got %d", len(conns))
	}
}

func TestListMCPTools_NilManager(t *testing.T) {
	handler := ListMCPTools(nil)
	req := httptest.NewRequest("GET", "/api/mcp/tools", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	tools := body["tools"].([]any)
	if len(tools) != 0 {
		t.Errorf("expected empty tools, got %d", len(tools))
	}
}

func TestListMCPTools_EmptyManager(t *testing.T) {
	mgr := mcp.NewConnectionManager()
	handler := ListMCPTools(mgr)
	req := httptest.NewRequest("GET", "/api/mcp/tools", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	// AllTools() may return nil which serializes as JSON null.
	if body["tools"] != nil {
		tools, ok := body["tools"].([]any)
		if ok && len(tools) != 0 {
			t.Errorf("expected 0 tools, got %d", len(tools))
		}
	}
}

func TestConnectMCPServer_NilManager(t *testing.T) {
	handler := ConnectMCPServer(nil, nil)
	req := httptest.NewRequest("POST", "/api/mcp/connect",
		strings.NewReader(`{"name":"test","transport":"stdio","command":"echo"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestConnectMCPServer_InvalidJSON(t *testing.T) {
	mgr := mcp.NewConnectionManager()
	handler := ConnectMCPServer(mgr, nil)
	req := httptest.NewRequest("POST", "/api/mcp/connect",
		strings.NewReader(`{bad`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// An unknown transport is a CLIENT error (invalid field value), so the handler must
// reject it 400 before ever attempting a connection — not the old generic 500.
func TestConnectMCPServer_BadTransport(t *testing.T) {
	mgr := mcp.NewConnectionManager()
	handler := ConnectMCPServer(mgr, nil)
	req := httptest.NewRequest("POST", "/api/mcp/connect",
		strings.NewReader(`{"name":"test","transport":"unknown"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (invalid transport is a client error)", rec.Code)
	}
}

// A missing required field is a 400, not a 500.
func TestConnectMCPServer_MissingName(t *testing.T) {
	mgr := mcp.NewConnectionManager()
	handler := ConnectMCPServer(mgr, nil)
	req := httptest.NewRequest("POST", "/api/mcp/connect",
		strings.NewReader(`{"transport":"sse","url":"http://x"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (missing name)", rec.Code)
	}
}

// A structurally-valid config whose connection fails is an upstream/transport problem:
// 502, not 500 (our internal state is fine; the MCP server couldn't be reached/spawned).
func TestConnectMCPServer_ConnectFailureIsBadGateway(t *testing.T) {
	mgr := mcp.NewConnectionManager()
	handler := ConnectMCPServer(mgr, nil)
	req := httptest.NewRequest("POST", "/api/mcp/connect",
		strings.NewReader(`{"name":"test","transport":"stdio","command":"/nonexistent/mcp-binary-xyz"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (connect/transport failure)", rec.Code)
	}
}

func TestDisconnectMCPServer_NilManager(t *testing.T) {
	r := chiRouter("POST", "/api/mcp/disconnect/{name}", DisconnectMCPServer(nil, nil))
	req := httptest.NewRequest("POST", "/api/mcp/disconnect/test", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestDisconnectMCPServer_NotFound(t *testing.T) {
	mgr := mcp.NewConnectionManager()
	r := chiRouter("POST", "/api/mcp/disconnect/{name}", DisconnectMCPServer(mgr, nil))
	req := httptest.NewRequest("POST", "/api/mcp/disconnect/nonexistent", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
