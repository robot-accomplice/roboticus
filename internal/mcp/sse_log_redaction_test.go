package mcp

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

// A configured server URL can carry a token in its userinfo or query. The sse logs name the
// server by origin only, so a log line never holds the token.
func TestSSELogs_NameTheServerWithoutItsToken(t *testing.T) {
	raw := "https://user:secret-pass@mcp.example.com/sse?token=secret-query"
	if got := originOf(raw); got != "https://mcp.example.com" {
		t.Fatalf("originOf = %q", got)
	}
	err := withoutURL(&url.Error{Op: "Get", URL: raw, Err: errors.New("dial tcp: timeout")})
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("error kept the URL: %v", err)
	}
}
