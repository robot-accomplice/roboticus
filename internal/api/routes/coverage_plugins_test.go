// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	agent "roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/plugin"
)

// =============================================================================
// Plugin routes
// =============================================================================

type stubPlugin struct {
	name    string
	version string
	tools   []plugin.ToolDef
}

func (s *stubPlugin) Name() string    { return s.name }
func (s *stubPlugin) Version() string { return s.version }
func (s *stubPlugin) Tools() []plugin.ToolDef {
	return s.tools
}
func (s *stubPlugin) Init() error { return nil }
func (s *stubPlugin) ExecuteTool(_ context.Context, toolName string, _ json.RawMessage) (*plugin.ToolResult, error) {
	return &plugin.ToolResult{Success: true, Output: "executed " + toolName}, nil
}
func (s *stubPlugin) Shutdown() error { return nil }

func newTestRegistry(t *testing.T) *plugin.Registry {
	t.Helper()
	reg := plugin.NewRegistry(nil, nil, plugin.PermissionPolicy{})
	p := &stubPlugin{
		name:    "test-plugin",
		version: "1.0.0",
		tools:   []plugin.ToolDef{{Name: "test-tool", Description: "A test tool"}},
	}
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	errs := reg.InitAll()
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	return reg
}

func TestListPlugins_NilRegistry(t *testing.T) {
	handler := ListPlugins(nil)
	req := httptest.NewRequest("GET", "/api/plugins", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	plugins := body["plugins"].([]any)
	if len(plugins) != 0 {
		t.Errorf("expected empty plugins, got %d", len(plugins))
	}
}

func TestListPlugins_WithPlugins(t *testing.T) {
	reg := newTestRegistry(t)
	handler := ListPlugins(reg)
	req := httptest.NewRequest("GET", "/api/plugins", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	plugins := body["plugins"].([]any)
	if len(plugins) != 1 {
		t.Errorf("expected 1 plugin, got %d", len(plugins))
	}
}

func TestListPluginTools_NilRegistry(t *testing.T) {
	handler := ListPluginTools(nil)
	req := httptest.NewRequest("GET", "/api/plugins/tools", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	tools := body["tools"].([]any)
	if len(tools) != 0 {
		t.Errorf("expected empty tools, got %d", len(tools))
	}
}

func TestListPluginTools_WithTools(t *testing.T) {
	reg := newTestRegistry(t)
	handler := ListPluginTools(reg)
	req := httptest.NewRequest("GET", "/api/plugins/tools", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := jsonBody(t, rec)
	tools := body["tools"].([]any)
	if len(tools) != 1 {
		t.Errorf("expected 1 tool, got %d", len(tools))
	}
}

func TestEnablePlugin_NilRegistry(t *testing.T) {
	r := chiRouter("POST", "/api/plugins/{name}/enable", EnablePlugin(nil, nil, nil))
	req := httptest.NewRequest("POST", "/api/plugins/test-plugin/enable", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestEnablePlugin_NotFound(t *testing.T) {
	reg := newTestRegistry(t)
	r := chiRouter("POST", "/api/plugins/{name}/enable", EnablePlugin(reg, nil, nil))
	req := httptest.NewRequest("POST", "/api/plugins/nonexistent/enable", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestEnablePlugin_Success(t *testing.T) {
	reg := newTestRegistry(t)
	tools := agent.NewToolRegistry()
	// First disable it.
	_ = reg.Disable("test-plugin")
	r := chiRouter("POST", "/api/plugins/{name}/enable", EnablePlugin(reg, tools, nil))
	req := httptest.NewRequest("POST", "/api/plugins/test-plugin/enable", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if tools.Get("test-tool") == nil {
		t.Fatal("plugin tool should be synced into main tool registry")
	}
}

func TestDisablePlugin_Success(t *testing.T) {
	reg := newTestRegistry(t)
	tools := agent.NewToolRegistry()
	agenttools.RegisterPluginTools(tools, reg)
	r := chiRouter("POST", "/api/plugins/{name}/disable", DisablePlugin(reg, tools, nil))
	req := httptest.NewRequest("POST", "/api/plugins/test-plugin/disable", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if tools.Get("test-tool") != nil {
		t.Fatal("disabled plugin tool should be removed from main tool registry")
	}
}

func TestDisablePlugin_NilRegistry(t *testing.T) {
	r := chiRouter("POST", "/api/plugins/{name}/disable", DisablePlugin(nil, nil, nil))
	req := httptest.NewRequest("POST", "/api/plugins/test-plugin/disable", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestDisablePlugin_NotFound(t *testing.T) {
	reg := newTestRegistry(t)
	r := chiRouter("POST", "/api/plugins/{name}/disable", DisablePlugin(reg, nil, nil))
	req := httptest.NewRequest("POST", "/api/plugins/nonexistent/disable", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestExecutePluginTool_NilRegistry(t *testing.T) {
	r := chiRouter("POST", "/api/plugins/tools/{tool}/execute", ExecutePluginTool(nil))
	req := httptest.NewRequest("POST", "/api/plugins/tools/test-tool/execute", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestExecutePluginTool_Success(t *testing.T) {
	reg := newTestRegistry(t)
	r := chiRouter("POST", "/api/plugins/tools/{tool}/execute", ExecutePluginTool(reg))
	req := httptest.NewRequest("POST", "/api/plugins/tools/test-tool/execute",
		strings.NewReader(`{"input":"hello"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["success"] != true {
		t.Errorf("success = %v, want true", body["success"])
	}
}

func TestExecutePluginTool_EmptyBody(t *testing.T) {
	reg := newTestRegistry(t)
	r := chiRouter("POST", "/api/plugins/tools/{tool}/execute", ExecutePluginTool(reg))
	req := httptest.NewRequest("POST", "/api/plugins/tools/test-tool/execute", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (empty body defaults to {})", rec.Code)
	}
}

func TestExecutePluginTool_NotFound(t *testing.T) {
	reg := newTestRegistry(t)
	r := chiRouter("POST", "/api/plugins/tools/{tool}/execute", ExecutePluginTool(reg))
	req := httptest.NewRequest("POST", "/api/plugins/tools/nonexistent/execute",
		strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
