package tools

import (
	"context"
	"io"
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

func TestHTTPFetchToolOutputIncludesSourceURL(t *testing.T) {
	const sourceURL = "https://example.com"
	tool := &HTTPFetchTool{
		httpClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       io.NopCloser(strings.NewReader(`<html><title>Example Domain</title><body>ok</body></html>`)),
				Request:    req,
			}, nil
		})},
	}
	result, err := tool.Execute(context.Background(), `{"url":"`+sourceURL+`"}`, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if result == nil {
		t.Fatal("expected result")
	}
	if !strings.Contains(result.Output, "Source URL: "+sourceURL) {
		t.Fatalf("output did not preserve source URL:\n%s", result.Output)
	}
	if !strings.Contains(result.Output, "HTTP 200") {
		t.Fatalf("output did not preserve HTTP status:\n%s", result.Output)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
