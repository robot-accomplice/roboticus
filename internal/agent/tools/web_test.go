package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebSearchToolReturnsErrorForCAPTCHAChallenge(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><title>DuckDuckGo</title><body>Unfortunately, bots use DuckDuckGo too. CAPTCHA challenge.</body></html>`))
	}))
	defer server.Close()

	tool := NewWebSearchTool(server.URL, "")
	_, err := tool.Execute(context.Background(), `{"query":"weather in Meyrin Switzerland"}`, nil)
	if err == nil {
		t.Fatal("Execute returned nil error for CAPTCHA challenge")
	}
	if !strings.Contains(err.Error(), "search provider challenge") {
		t.Fatalf("error = %q, want search provider challenge", err.Error())
	}
}
