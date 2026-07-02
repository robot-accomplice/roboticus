package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// #41: web_search's configured endpoint is trusted (a local search gateway must keep working),
// but a search provider must not be able to REDIRECT the client onto a private/reserved/metadata
// address — that is the real SSRF escalation http_fetch's policy also blocks. The initial request
// to the (loopback) test server is allowed; the 302 it returns to an internal IP is refused.
func TestWebSearch_BlocksRedirectToPrivateIP(t *testing.T) {
	// Redirect targets on a DIFFERENT host than the trusted (loopback) test server: each is a
	// private/reserved/metadata address the dial-time IP pin must refuse. (A redirect back to the
	// trusted configured host itself is legitimately allowed — that host is operator-trusted.)
	targets := []string{
		"http://169.254.169.254/latest/meta-data/", // cloud metadata
		"http://10.0.0.5/internal",
		"http://192.168.1.1/admin",
		"http://172.16.0.1/admin",
	}
	for _, dst := range targets {
		dst := dst
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, dst, http.StatusFound)
		}))

		tool := NewWebSearchTool(srv.URL, "")
		_, err := tool.Execute(context.Background(), `{"query":"anything"}`, nil)
		srv.Close()
		if err == nil {
			t.Errorf("redirect to %q must be blocked, got no error", dst)
			continue
		}
		if !strings.Contains(err.Error(), "redirect blocked") && !strings.Contains(err.Error(), "private or reserved") {
			t.Errorf("redirect to %q: expected an SSRF redirect block, got %v", dst, err)
		}
	}
}

// A local search gateway (loopback) is a legitimate operator config and must still work: the
// initial request is trusted and NOT blocked (advise, don't parent).
func TestWebSearch_AllowsTrustedLoopbackGateway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"t","url":"https://ex.com","content":"c"}]}`))
	}))
	defer srv.Close()

	tool := NewWebSearchTool(srv.URL, "")
	res, err := tool.Execute(context.Background(), `{"query":"hello"}`, nil)
	if err != nil {
		t.Fatalf("a trusted loopback search gateway must not be blocked: %v", err)
	}
	if res == nil || !strings.Contains(res.Output, "https://ex.com") {
		t.Fatalf("expected parsed results from the local gateway, got %+v", res)
	}
}
