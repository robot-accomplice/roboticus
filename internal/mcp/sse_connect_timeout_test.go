package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A server that accepts the connection and never answers must not hold a request for the whole
// post timeout (30 s): every tool call to it would wait that long. connect_timeout_seconds bounds
// the wait for the response headers.
func TestSSETransport_SilentServerFailsWithinConnectTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release // never sends headers until the test ends
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tr, err := NewSSETransportWithConfig(ctx, McpServerConfig{URL: srv.URL, ConnectTimeoutSeconds: 1})
	if err != nil {
		t.Fatalf("NewSSETransportWithConfig: %v", err)
	}
	defer func() { _ = tr.Close() }()

	start := time.Now()
	err = tr.Send(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err == nil {
		t.Fatal("Send to a silent server returned no error")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("Send waited %s; connect_timeout_seconds = 1 must end it near 1 s", elapsed)
	}
}
