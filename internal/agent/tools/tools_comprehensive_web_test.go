// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// WebSearchTool
// ---------------------------------------------------------------------------

func TestWebSearchTool_Properties(t *testing.T) {
	tool := NewWebSearchTool("", "")
	if tool.Name() != "web_search" {
		t.Errorf("name = %q", tool.Name())
	}
	if tool.Description() == "" {
		t.Error("empty description")
	}
	if tool.Risk() != RiskCaution {
		t.Errorf("risk = %v", tool.Risk())
	}

	var parsed map[string]any
	if err := json.Unmarshal(tool.ParameterSchema(), &parsed); err != nil {
		t.Fatalf("invalid schema: %v", err)
	}
}

func TestWebSearchTool_InvalidJSON(t *testing.T) {
	tool := NewWebSearchTool("http://localhost:9999", "")
	_, err := tool.Execute(context.Background(), `{bad`, &Context{})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestWebSearchTool_EmptyQuery(t *testing.T) {
	tool := NewWebSearchTool("http://localhost:9999", "")
	_, err := tool.Execute(context.Background(), `{"query":""}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "query is required") {
		t.Errorf("expected query required error, got: %v", err)
	}
}

func TestWebSearchTool_NoDefaultConsumerSearchURL(t *testing.T) {
	tool := NewWebSearchTool("", "")
	if tool.searchURL != "" {
		t.Errorf("default URL = %q, want empty until configured", tool.searchURL)
	}
}

func TestWebSearchTool_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "test query" {
			t.Errorf("query = %q", r.URL.Query().Get("q"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]string{
				{"title": "Result 1", "url": "https://example.com", "content": "Test content"},
			},
		})
	}))
	defer srv.Close()

	tool := NewWebSearchTool(srv.URL, "test-key")
	result, err := tool.Execute(context.Background(), `{"query":"test query","num_results":3}`, &Context{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(result.Output, "Result 1") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestWebSearchTool_AllowsConfiguredSearchAPIPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			t.Errorf("path = %q, want /search", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]string{
				{"title": "API Result", "url": "https://example.com", "content": "Configured gateway content"},
			},
		})
	}))
	defer srv.Close()

	tool := NewWebSearchTool(srv.URL+"/search", "")
	result, err := tool.Execute(context.Background(), `{"query":"test query"}`, &Context{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(result.Output, "API Result") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestWebSearchTool_NoResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
	}))
	defer srv.Close()

	tool := NewWebSearchTool(srv.URL, "")
	result, err := tool.Execute(context.Background(), `{"query":"nothing"}`, &Context{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output != "No results found." {
		t.Errorf("output = %q", result.Output)
	}
}

func TestWebSearchTool_APIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal error"))
	}))
	defer srv.Close()

	tool := NewWebSearchTool(srv.URL, "")
	_, err := tool.Execute(context.Background(), `{"query":"test"}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("expected 500 error, got: %v", err)
	}
}

func TestWebSearchTool_NumResultsClamped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := r.URL.Query().Get("count")
		if count != "5" {
			t.Errorf("count should be clamped to 5, got %q", count)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
	}))
	defer srv.Close()

	tool := NewWebSearchTool(srv.URL, "")
	_, _ = tool.Execute(context.Background(), `{"query":"test","num_results":99}`, &Context{})
}

// ---------------------------------------------------------------------------
// HTTPFetchTool
// ---------------------------------------------------------------------------

func TestHTTPFetchTool_Properties(t *testing.T) {
	tool := NewHTTPFetchTool()
	if tool.Name() != "http_fetch" {
		t.Errorf("name = %q", tool.Name())
	}
	if tool.Risk() != RiskCaution {
		t.Errorf("risk = %v", tool.Risk())
	}

	var parsed map[string]any
	if err := json.Unmarshal(tool.ParameterSchema(), &parsed); err != nil {
		t.Fatalf("invalid schema: %v", err)
	}
}

func TestHTTPFetchTool_InvalidJSON(t *testing.T) {
	tool := NewHTTPFetchTool()
	_, err := tool.Execute(context.Background(), `{bad`, &Context{})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestHTTPFetchTool_EmptyURL(t *testing.T) {
	tool := NewHTTPFetchTool()
	_, err := tool.Execute(context.Background(), `{"url":""}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "url is required") {
		t.Errorf("expected url required error, got: %v", err)
	}
}

func TestHTTPFetchTool_BadScheme(t *testing.T) {
	tool := NewHTTPFetchTool()
	_, err := tool.Execute(context.Background(), `{"url":"ftp://example.com"}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "only http and https") {
		t.Errorf("expected scheme error, got: %v", err)
	}
}

func TestHTTPFetchTool_PrivateHost(t *testing.T) {
	tool := NewHTTPFetchTool()
	for _, host := range []string{"http://localhost/path", "http://127.0.0.1/path"} {
		_, err := tool.Execute(context.Background(), fmt.Sprintf(`{"url":"%s"}`, host), &Context{})
		if err == nil || !strings.Contains(err.Error(), "private") {
			t.Errorf("expected private host error for %s, got: %v", host, err)
		}
	}
}

func TestHTTPFetchTool_PrivateHostBlocked_Localhost(t *testing.T) {
	// httptest.NewServer binds to 127.0.0.1 which is private; verify SSRF protection works
	tool := NewHTTPFetchTool()
	_, err := tool.Execute(context.Background(), `{"url":"http://127.0.0.1:9999/test"}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "private") {
		t.Errorf("expected private host error, got: %v", err)
	}
}

func TestHTTPFetchTool_PrivateHostBlocked_10x(t *testing.T) {
	tool := NewHTTPFetchTool()
	_, err := tool.Execute(context.Background(), `{"url":"http://10.0.0.1/test"}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "private") {
		t.Errorf("expected private host error, got: %v", err)
	}
}

func TestHTTPFetchTool_PrivateHostBlocked_192168(t *testing.T) {
	tool := NewHTTPFetchTool()
	_, err := tool.Execute(context.Background(), `{"url":"http://192.168.1.1/test"}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "private") {
		t.Errorf("expected private host error, got: %v", err)
	}
}

// ---------------------------------------------------------------------------
// isPrivateHost / isPrivateHostString
// ---------------------------------------------------------------------------

func TestIsPrivateHostString(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"0.0.0.0", true},
		{"localhost", true},
		{"10.0.0.1", true},
		{"192.168.1.1", true},
		{"169.254.169.254", true},
		{"172.16.0.1", true},
		{"172.31.255.255", true},
		{"172.15.0.1", false},
		{"172.32.0.1", false},
		{"::ffff:127.0.0.1", true},
		{"fe80::1", true},
		{"8.8.8.8", false},
		{"example.com", false},
	}

	for _, tc := range tests {
		t.Run(tc.host, func(t *testing.T) {
			got := isPrivateHostString(tc.host)
			if got != tc.want {
				t.Errorf("isPrivateHostString(%q) = %v, want %v", tc.host, got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// agentTableName helper
// ---------------------------------------------------------------------------

func TestAgentTableName(t *testing.T) {
	got := agentTableName("bot1", "notes")
	if got != "agent_bot1_notes" {
		t.Errorf("agentTableName = %q", got)
	}
}

// ---------------------------------------------------------------------------
// All tool Risk() methods coverage
// ---------------------------------------------------------------------------

func TestAllToolRiskLevels(t *testing.T) {
	composeSkill := NewComposeSkillTool(t.TempDir())
	tests := []struct {
		tool Tool
		want RiskLevel
	}{
		{&EchoTool{}, RiskSafe},
		{&ReadFileTool{}, RiskCaution},
		{&WriteFileTool{}, RiskCaution},
		{&EditFileTool{}, RiskCaution},
		{&ListDirectoryTool{}, RiskCaution},
		{&SearchFilesTool{}, RiskCaution},
		{&GlobFilesTool{}, RiskCaution},
		{&BashTool{}, RiskDangerous},
		{&RuntimeContextTool{}, RiskSafe},
		{&CreateTableTool{}, RiskCaution},
		{&QueryTableTool{}, RiskCaution},
		{&InsertRowTool{}, RiskCaution},
		{&AlterTableTool{}, RiskCaution},
		{&DropTableTool{}, RiskCaution},
		{&CronTool{}, RiskCaution},
		{&MemoryStatsTool{}, RiskSafe},
		{&SubagentRosterTool{}, RiskSafe},
		{&AvailableSkillsTool{}, RiskSafe},
		{composeSkill, RiskDangerous},
		{&ComposeSubagentTool{}, RiskDangerous},
		{&OrchestrateSubagentsTool{}, RiskDangerous},
		{&TaskStatusTool{}, RiskSafe},
		{&ListOpenTasksTool{}, RiskSafe},
		{&RetryTaskTool{}, RiskDangerous},
		{NewIntrospectionTool("", "", func() []string { return nil }), RiskSafe},
		{NewWebSearchTool("", ""), RiskCaution},
		{NewHTTPFetchTool(), RiskCaution},
		{NewGholaTool(""), RiskCaution},
	}

	for _, tc := range tests {
		t.Run(tc.tool.Name(), func(t *testing.T) {
			if got := tc.tool.Risk(); got != tc.want {
				t.Errorf("%s.Risk() = %v, want %v", tc.tool.Name(), got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// WebSearchTool - non-JSON response (fallback path)
// ---------------------------------------------------------------------------

func TestWebSearchTool_NonJSONResponseFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("plain text response"))
	}))
	defer srv.Close()

	tool := NewWebSearchTool(srv.URL, "")
	_, err := tool.Execute(context.Background(), `{"query":"test"}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "non-JSON") {
		t.Fatalf("error = %v, want non-JSON search API error", err)
	}
}

func TestWebSearchTool_ConsumerSearchPageURLFails(t *testing.T) {
	for _, rawURL := range []string{
		"https://html.duckduckgo.com/html/",
		"https://www.google.com/search",
	} {
		tool := NewWebSearchTool(rawURL, "")
		_, err := tool.Execute(context.Background(), `{"query":"alpha","num_results":2}`, &Context{})
		if err == nil || !strings.Contains(err.Error(), "configured JSON search API") {
			t.Fatalf("%s error = %v, want configured JSON search API error", rawURL, err)
		}
	}
}
