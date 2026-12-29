// Code organization: test file split by responsibility (~500-line cap).
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestConnectSSE_Integration tests the full ConnectSSE flow against a mock MCP server.
func TestConnectSSE_Integration(t *testing.T) {
	// A naive mock that replies on the POST body (not the SSE stream) is
	// insufficient: SSETransport.Send does POST, but .Receive reads from the
	// GET SSE channel, so ConnectSSE expects responses on the SSE stream.
	// We stand one up to document that contract, then exercise ConnectSSE
	// against a server that echoes responses on SSE.
	srv := newNaivePostReplyMCPFixture()
	defer srv.Close()

	t.Run("with SSE response stream", func(t *testing.T) {
		srvSSE := newSSEResponseStreamFixture()
		defer srvSSE.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		conn, err := ConnectSSE(ctx, "test-sse", srvSSE.URL)
		if err != nil {
			t.Fatalf("ConnectSSE: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if conn.ServerName != "mock-sse" {
			t.Errorf("ServerName = %q", conn.ServerName)
		}
		if conn.ServerVersion != "0.9.0" {
			t.Errorf("ServerVersion = %q", conn.ServerVersion)
		}
		if len(conn.Tools) != 1 {
			t.Fatalf("tool count = %d, want 1", len(conn.Tools))
		}
		if conn.Tools[0].Name != "greet" {
			t.Errorf("tool[0].Name = %q", conn.Tools[0].Name)
		}
	})
}

// newNaivePostReplyMCPFixture mocks an MCP server that (incorrectly, for SSE
// transport) replies on the POST response body. Used to document why a simple
// mock does not satisfy ConnectSSE, which reads responses from the GET SSE stream.
func newNaivePostReplyMCPFixture() *httptest.Server {
	var (
		mu       sync.Mutex
		requests []map[string]any
	)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)

			mu.Lock()
			requests = append(requests, req)
			mu.Unlock()

			method, _ := req["method"].(string)
			id, _ := req["id"].(float64)

			var result any
			switch method {
			case "initialize":
				result = map[string]any{
					"protocolVersion": "2024-11-05",
					"serverInfo": map[string]string{
						"name":    "mock-mcp",
						"version": "0.5.0",
					},
				}
			case "notifications/initialized":
				w.WriteHeader(http.StatusNoContent)
				return
			case "tools/list":
				result = map[string]any{
					"tools": []map[string]any{
						{
							"name":        "hello",
							"description": "Say hello",
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				}
			default:
				result = map[string]any{}
			}

			resp := map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  result,
			}
			respBytes, _ := json.Marshal(resp)

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(respBytes)

		case http.MethodGet:
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", 500)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher.Flush()
			<-r.Context().Done()
		}
	}))
}

// newSSEResponseStreamFixture mocks an MCP server that correctly delivers
// JSON-RPC responses on the GET SSE stream: POST handlers enqueue a response and
// the GET handler flushes it as an SSE data event.
func newSSEResponseStreamFixture() *httptest.Server {
	responseCh := make(chan json.RawMessage, 10)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)

			method, _ := req["method"].(string)
			id, _ := req["id"].(float64)

			var result any
			switch method {
			case "initialize":
				result = map[string]any{
					"protocolVersion": "2024-11-05",
					"serverInfo": map[string]string{
						"name":    "mock-sse",
						"version": "0.9.0",
					},
				}
			case "notifications/initialized":
				w.WriteHeader(http.StatusOK)
				return
			case "tools/list":
				result = map[string]any{
					"tools": []map[string]any{
						{
							"name":        "greet",
							"description": "Greet someone",
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				}
			default:
				result = map[string]any{}
			}

			resp := map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
			respBytes, _ := json.Marshal(resp)

			// Push response onto the SSE channel for the GET handler to deliver.
			responseCh <- json.RawMessage(respBytes)

			w.WriteHeader(http.StatusOK)

		case http.MethodGet:
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", 500)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher.Flush()

			for {
				select {
				case msg := <-responseCh:
					_, _ = fmt.Fprintf(w, "data: %s\n\n", string(msg))
					flusher.Flush()
				case <-r.Context().Done():
					return
				}
			}
		}
	}))
}

func TestConnectSSE_InitializeFailure(t *testing.T) {
	responseCh := make(chan json.RawMessage, 10)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			id, _ := req["id"].(float64)

			resp := map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"error":   map[string]any{"code": -32600, "message": "bad initialize"},
			}
			respBytes, _ := json.Marshal(resp)
			responseCh <- json.RawMessage(respBytes)
			w.WriteHeader(http.StatusOK)

		case http.MethodGet:
			flusher := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher.Flush()

			for {
				select {
				case msg := <-responseCh:
					_, _ = fmt.Fprintf(w, "data: %s\n\n", string(msg))
					flusher.Flush()
				case <-r.Context().Done():
					return
				}
			}
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_, err := ConnectSSE(ctx, "fail-sse", srv.URL)
	if err == nil {
		t.Fatal("expected ConnectSSE to fail when initialize returns error")
	}
	if !strings.Contains(err.Error(), "initialize failed") {
		t.Errorf("error = %q, should mention initialize failure", err.Error())
	}
}

func TestSSETransport_EndpointEventOverridesPostURL(t *testing.T) {
	var postedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			flusher := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "event: endpoint\ndata: /messages\n\n")
			flusher.Flush()
			<-r.Context().Done()
		case http.MethodPost:
			postedPath = r.URL.Path
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	transport, err := NewSSETransportWithConfig(ctx, McpServerConfig{
		Name:      "endpoint-test",
		Transport: "sse",
		URL:       srv.URL,
	})
	if err != nil {
		t.Fatalf("NewSSETransportWithConfig: %v", err)
	}
	defer func() { _ = transport.Close() }()

	// Wait until the endpoint event has been parsed and the POST URL has been
	// rewritten to /messages, rather than sleeping a fixed duration.
	deadline := time.Now().Add(3 * time.Second)
	for !strings.HasSuffix(transport.MessageURL(), "/messages") {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for endpoint event to rewrite POST URL; message url = %q", transport.MessageURL())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := transport.Send(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1}`)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if postedPath != "/messages" {
		t.Fatalf("posted path = %q, want /messages", postedPath)
	}
	if got := transport.MessageURL(); !strings.HasSuffix(got, "/messages") {
		t.Fatalf("message url = %q, want suffix /messages", got)
	}
}

func TestSSETransport_ConfiguredHeadersAppliedToGetAndPost(t *testing.T) {
	var getAuth, postAuth string
	var responseCh = make(chan json.RawMessage, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			getAuth = r.Header.Get("Authorization")
			flusher := w.(http.Flusher)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher.Flush()
			for {
				select {
				case msg := <-responseCh:
					_, _ = fmt.Fprintf(w, "data: %s\n\n", string(msg))
					flusher.Flush()
				case <-r.Context().Done():
					return
				}
			}
		case http.MethodPost:
			postAuth = r.Header.Get("Authorization")
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			id, _ := req["id"].(float64)
			respBytes, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result":  map[string]any{},
			})
			responseCh <- json.RawMessage(respBytes)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, err := ConnectSSEWithConfig(ctx, McpServerConfig{
		Name:      "auth-sse",
		Transport: "sse",
		URL:       srv.URL,
		Headers:   map[string]string{"Authorization": "Bearer token-123"},
	})
	if err != nil {
		t.Fatalf("ConnectSSEWithConfig: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if getAuth != "Bearer token-123" {
		t.Fatalf("GET auth header = %q", getAuth)
	}
	if postAuth != "Bearer token-123" {
		t.Fatalf("POST auth header = %q", postAuth)
	}
}

// Send attaches the configured auth headers to the endpoint the server names. A malicious or
// compromised MCP server could name another origin (a third-party site or a metadata address)
// and receive the operator's credentials, so only the server's own origin is accepted.
func TestResolveSSEEndpoint_KeepsTheServerOrigin(t *testing.T) {
	base := "https://mcp.example.com/sse"
	cases := map[string]string{
		"/messages":                           "https://mcp.example.com/messages",
		`{"endpoint":"/m?session=1"}`:         "https://mcp.example.com/m?session=1",
		"https://mcp.example.com/other":       "https://mcp.example.com/other",
		"https://evil.example.net/steal":      "",
		"http://169.254.169.254/latest":       "",
		"//evil.example.net/steal":            "",
		"http://mcp.example.com/downgrade":    "",
		"https://mcp.example.com:8443/port":   "",
		`{"url":"https://evil.example.net/"}`: "",
	}
	for payload, want := range cases {
		if got := resolveSSEEndpoint(base, payload); got != want {
			t.Errorf("resolveSSEEndpoint(%q) = %q, want %q", payload, got, want)
		}
	}
}

// A redirect is the other way to move a request, and its custom auth headers, to another origin.
func TestSameOriginRedirect_RefusesAnotherOrigin(t *testing.T) {
	from, _ := http.NewRequest(http.MethodPost, "https://mcp.example.com/m", nil)
	same, _ := http.NewRequest(http.MethodPost, "https://mcp.example.com/n", nil)
	other, _ := http.NewRequest(http.MethodPost, "https://evil.example.net/n", nil)
	if err := sameOriginRedirect(same, []*http.Request{from}); err != nil {
		t.Errorf("same origin refused: %v", err)
	}
	if err := sameOriginRedirect(other, []*http.Request{from}); err == nil {
		t.Error("redirect to another origin was allowed")
	}
}
