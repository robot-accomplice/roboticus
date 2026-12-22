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

func NewSSETransport(ctx context.Context, url string) (*SSETransport, error) {
	return NewSSETransportWithConfig(ctx, McpServerConfig{URL: url})
}

func ConnectSSE(ctx context.Context, name, url string) (*Connection, error) {
	return ConnectSSEWithConfig(ctx, McpServerConfig{Name: name, URL: url, Transport: "sse"})
}

func TestSSETransport_SendAndReceive(t *testing.T) {
	// Create a server that accepts POST for sends and GET for SSE stream.
	var (
		mu          sync.Mutex
		received    []json.RawMessage
		getReceived bool
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			received = append(received, json.RawMessage(body))
			mu.Unlock()
			w.WriteHeader(http.StatusOK)

		case http.MethodGet:
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", http.StatusInternalServerError)
				return
			}
			mu.Lock()
			getReceived = true
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)

			// Send a response for the initialize call.
			data := `{"jsonrpc":"2.0","id":0,"result":{"status":"ok"}}`
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()

			// Keep alive until client disconnects.
			<-r.Context().Done()
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	transport, err := NewSSETransport(ctx, srv.URL)
	if err != nil {
		t.Fatalf("NewSSETransport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	// Wait until the server has actually received the SSE GET, i.e. the
	// listener goroutine is connected, rather than sleeping a fixed duration.
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		connected := getReceived
		mu.Unlock()
		if connected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for SSE GET to reach server")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Test Send.
	msg := json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"test"}`)
	if err := transport.Send(ctx, msg); err != nil {
		t.Fatalf("Send: %v", err)
	}

	mu.Lock()
	sendCount := len(received)
	mu.Unlock()
	if sendCount != 1 {
		t.Errorf("server received %d messages, want 1", sendCount)
	}

	// Test Receive (reads the pre-sent SSE data event).
	resp, err := transport.Receive(ctx)
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if resp == nil {
		t.Fatal("received nil response")
	}

	var parsed map[string]any
	if err := json.Unmarshal(resp, &parsed); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if parsed["jsonrpc"] != "2.0" {
		t.Errorf("jsonrpc = %v", parsed["jsonrpc"])
	}
}

func TestSSETransport_Send_ServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		// SSE stream: keep alive.
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	transport, err := NewSSETransport(ctx, srv.URL)
	if err != nil {
		t.Fatalf("NewSSETransport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	err = transport.Send(ctx, json.RawMessage(`{"test":true}`))
	if err == nil {
		t.Fatal("expected error for 500 response")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error should mention status code: %v", err)
	}
}

func TestSSETransport_UsesSeparatePostTimeoutWithoutTimingOutStream(t *testing.T) {
	postStarted := make(chan struct{})
	releasePost := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			close(postStarted)
			<-releasePost
		case http.MethodGet:
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	transport, err := NewSSETransport(ctx, srv.URL)
	if err != nil {
		t.Fatalf("NewSSETransport: %v", err)
	}
	defer func() { _ = transport.Close() }()
	defer close(releasePost)
	if transport.streamClient.Timeout != 0 {
		t.Fatalf("stream client timeout = %v, want no timeout for long-lived SSE", transport.streamClient.Timeout)
	}
	transport.postClient.Timeout = 50 * time.Millisecond

	err = transport.Send(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"slow"}`))
	if err == nil {
		t.Fatal("expected timed-out POST error")
	}
	if !strings.Contains(err.Error(), "Client.Timeout") && !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("error = %v, want POST timeout", err)
	}
	select {
	case <-postStarted:
	default:
		t.Fatal("POST handler was not reached")
	}
	select {
	case <-transport.done:
		t.Fatal("POST timeout should not close the long-lived SSE stream")
	default:
	}
}

func TestSSETransport_Receive_ContextCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	transport, err := NewSSETransport(ctx, srv.URL)
	if err != nil {
		t.Fatalf("NewSSETransport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	// Cancel the context before trying to receive.
	receiveCtx, receiveCancel := context.WithCancel(context.Background())
	receiveCancel()

	_, err = transport.Receive(receiveCtx)
	if err == nil {
		t.Fatal("expected error from canceled context")
	}
}

func TestSSETransport_Close(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx := context.Background()
	transport, err := NewSSETransport(ctx, srv.URL)
	if err != nil {
		t.Fatalf("NewSSETransport: %v", err)
	}

	err = transport.Close()
	if err != nil {
		t.Fatalf("Close: %v", err)
	}

	// After close, the done channel should be closed (listenSSE goroutine exited).
	select {
	case <-transport.done:
		// expected
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for done channel")
	}
}

func TestSSETransport_ListenSSE_SkipsNonDataLines(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusOK)
			return
		}
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		// Send various SSE lines: comments, event names, empty data, and [DONE].
		_, _ = fmt.Fprintf(w, ": this is a comment\n")
		_, _ = fmt.Fprintf(w, "event: ping\n")
		_, _ = fmt.Fprintf(w, "data: \n")       // empty data, should be skipped
		_, _ = fmt.Fprintf(w, "data: [DONE]\n") // [DONE] sentinel, should be skipped
		_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":\"ok\"}\n\n")
		flusher.Flush()

		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	transport, err := NewSSETransport(ctx, srv.URL)
	if err != nil {
		t.Fatalf("NewSSETransport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	// Should only receive the valid JSON data event.
	msg, err := transport.Receive(ctx)
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(msg, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if parsed["result"] != "ok" {
		t.Errorf("result = %v", parsed["result"])
	}
}

func TestSSETransport_Receive_ConnectionClosed(t *testing.T) {
	// Server sends one message then closes the connection.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusOK)
			return
		}
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "data: {\"id\":1}\n\n")
		flusher.Flush()
		// Server closes connection immediately.
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	transport, err := NewSSETransport(ctx, srv.URL)
	if err != nil {
		t.Fatalf("NewSSETransport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	// First receive should succeed.
	msg, err := transport.Receive(ctx)
	if err != nil {
		t.Fatalf("first Receive: %v", err)
	}
	if msg == nil {
		t.Fatal("first message should not be nil")
	}

	// After the server closes, the messages channel eventually closes.
	// Wait for the listenSSE goroutine to finish.
	select {
	case <-transport.done:
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for listener to close")
	}

	// Next receive should return error (channel closed).
	_, err = transport.Receive(ctx)
	if err == nil {
		t.Fatal("expected error after connection closed")
	}
}
