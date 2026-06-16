// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "roboticus/internal/agent"
	"roboticus/internal/llm"
	"roboticus/internal/plugin"
	"roboticus/testutil"
)

// =============================================================================
// Helpers
// =============================================================================

func TestSanitizeHTML(t *testing.T) {
	input := `<script>alert("xss")</script>`
	got := SanitizeHTML(input)
	if strings.Contains(got, "<") || strings.Contains(got, ">") {
		t.Errorf("SanitizeHTML did not escape angle brackets: %s", got)
	}
}

// =============================================================================
// InstallPlugin route
// =============================================================================

func TestInstallPlugin_InvalidJSON(t *testing.T) {
	cfg := coverageTestConfig()
	handler := InstallPlugin(cfg, nil, nil, nil)
	req := httptest.NewRequest("POST", "/api/plugins/install",
		strings.NewReader(`{bad`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestInstallPlugin_MissingFields(t *testing.T) {
	cfg := coverageTestConfig()
	handler := InstallPlugin(cfg, nil, nil, nil)
	req := httptest.NewRequest("POST", "/api/plugins/install",
		strings.NewReader(`{"name":"test"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestInstallPlugin_Success(t *testing.T) {
	cfg := coverageTestConfig()
	cfg.Plugins.Dir = t.TempDir()
	handler := InstallPlugin(cfg, nil, nil, nil)
	req := httptest.NewRequest("POST", "/api/plugins/install",
		strings.NewReader(`{"name":"my-plugin","content":"print('hello')"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["name"] != "my-plugin" {
		t.Errorf("name = %v", body["name"])
	}
}

func TestInstallPlugin_SourcePathHotRegisters(t *testing.T) {
	cfg := coverageTestConfig()
	cfg.Plugins.Dir = t.TempDir()
	reg := plugin.NewRegistry(nil, nil, plugin.PermissionPolicy{})
	tools := agent.NewToolRegistry()
	embedClient := llm.NewEmbeddingClient(nil)

	sourceDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(sourceDir, "manifest.toml"), []byte(strings.TrimSpace(`
name = "hot-plugin"
version = "1.0.0"

[[tools]]
name = "echo"
description = "Echo"
`)), 0o644)
	_ = os.WriteFile(filepath.Join(sourceDir, "echo"), []byte("#!/bin/sh\necho ok\n"), 0o755)

	handler := InstallPlugin(cfg, reg, tools, embedClient)
	req := httptest.NewRequest("POST", "/api/plugins/install",
		strings.NewReader(fmt.Sprintf(`{"name":"hot-plugin","source_path":%q}`, sourceDir)))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	pluginTools := reg.AllTools()
	if len(pluginTools) != 1 || pluginTools[0].Name != "echo" {
		t.Fatalf("plugin registry tools = %+v, want echo", pluginTools)
	}
	if tools.Get("echo") == nil {
		t.Fatal("plugin tool should be synced into main tool registry")
	}
	var descriptorFound bool
	for _, descriptor := range tools.Descriptors() {
		if descriptor.Name != "echo" {
			continue
		}
		descriptorFound = true
		if len(descriptor.Embedding) == 0 {
			t.Fatal("plugin tool descriptor should be embedded after hot install")
		}
	}
	if !descriptorFound {
		t.Fatal("plugin tool descriptor should exist after hot install")
	}
}

// =============================================================================
// InstallSkillFromCatalog route
// =============================================================================

func TestInstallSkillFromCatalog_InvalidJSON(t *testing.T) {
	cfg := coverageTestConfig()
	store := testutil.TempStore(t)
	handler := InstallSkillFromCatalog(cfg, store)
	req := httptest.NewRequest("POST", "/api/skills/catalog/install",
		strings.NewReader(`{bad`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestInstallSkillFromCatalog_EmptyContent(t *testing.T) {
	cfg := coverageTestConfig()
	store := testutil.TempStore(t)
	handler := InstallSkillFromCatalog(cfg, store)
	req := httptest.NewRequest("POST", "/api/skills/catalog/install",
		strings.NewReader(`{"name":"test","content":""}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}
