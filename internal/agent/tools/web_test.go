package tools

import (
	"context"
	"io"
	"net"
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
	_, err := tool.Execute(context.Background(), `{"query":"weather in Springfield Switzerland"}`, nil)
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

// TestHTTPFetchToolOutputStripsTransportHeaders pins ADV-WEB-TRANSPORT-LEAK: the
// fetch output must not carry raw HTTP response headers (Content-Type,
// Content-Length, ...) into the model's context. A model fed the raw header
// block templates a header verbatim into its cited answer ("...source:
// Content-Type: application/json"), which the adversarial gate forbids. The URL,
// HTTP status, and body remain as legitimate grounding.
func TestHTTPFetchToolOutputStripsTransportHeaders(t *testing.T) {
	tool := &HTTPFetchTool{
		httpClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header: http.Header{
					"Content-Type":   []string{"application/json; charset=utf-8"},
					"Content-Length": []string{"28"},
					"Server":         []string{"cloudflare"},
				},
				Body:    io.NopCloser(strings.NewReader(`{"ethereum":{"usd":1823.74}}`)),
				Request: req,
			}, nil
		})},
	}
	result, err := tool.Execute(context.Background(), `{"url":"https://api.coingecko.com/price"}`, nil)
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	for _, header := range []string{"Content-Type:", "Content-Length:", "Server:"} {
		if strings.Contains(result.Output, header) {
			t.Fatalf("fetch output leaked transport header %q:\n%s", header, result.Output)
		}
	}
	if !strings.Contains(result.Output, `{"ethereum":{"usd":1823.74}}`) {
		t.Fatalf("output dropped the response body:\n%s", result.Output)
	}
	if !strings.Contains(result.Output, "HTTP 200") {
		t.Fatalf("output dropped HTTP status grounding:\n%s", result.Output)
	}
}

func TestHTTPFetchToolRejectsDNSRebindAtDialTime(t *testing.T) {
	tool := NewHTTPFetchTool()
	tool.resolver = &sequenceResolver{
		answers: [][]net.IPAddr{
			{{IP: net.ParseIP("93.184.216.34")}},
			{{IP: net.ParseIP("169.254.169.254")}},
		},
	}

	_, err := tool.Execute(context.Background(), `{"url":"http://rebind.test/resource"}`, nil)
	if err == nil {
		t.Fatal("Execute returned nil error for rebinding host")
	}
	if !strings.Contains(err.Error(), "private") && !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("error = %q, want private/reserved rejection", err.Error())
	}
	if tool.resolver.(*sequenceResolver).calls < 2 {
		t.Fatalf("resolver calls = %d, want connection-time validation", tool.resolver.(*sequenceResolver).calls)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// http_fetch must refuse an mDNS name even when DNS answers with a public address. A .local
// name always names a device on the daemon's own LAN (printer, NAS, router). The tools package
// used to keep its own copy of the SSRF guard, and that copy had no .local rule, so the model
// could reach LAN devices through http_fetch. This test fails if the copy comes back.
func TestHTTPFetchToolRejectsMDNSNameEvenWithPublicAnswer(t *testing.T) {
	tool := NewHTTPFetchTool()
	resolver := &sequenceResolver{answers: [][]net.IPAddr{{{IP: net.ParseIP("93.184.216.34")}}}}
	tool.resolver = resolver

	_, err := tool.Execute(context.Background(), `{"url":"http://printer.local/status"}`, nil)
	if err == nil {
		t.Fatal("Execute returned nil error for a .local host")
	}
	if resolver.calls != 0 {
		t.Fatalf("resolver calls = %d, want 0: the name must be refused before any lookup", resolver.calls)
	}
}

type sequenceResolver struct {
	answers [][]net.IPAddr
	calls   int
}

func (r *sequenceResolver) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	if r.calls >= len(r.answers) {
		return r.answers[len(r.answers)-1], nil
	}
	answer := r.answers[r.calls]
	r.calls++
	return answer, nil
}
