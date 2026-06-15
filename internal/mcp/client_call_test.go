// Code organization: test file split by responsibility (~500-line cap).
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// --- Connection.call tests using mockTransport ---

func TestConnection_Call_Success(t *testing.T) {
	// The atomic nextID is shared across tests; capture the next expected value.
	expectedID := int64(0)

	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, map[string]string{"status": "ok"}),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	result, err := conn.call(context.Background(), "test/method", map[string]string{"key": "value"})
	if err != nil {
		t.Fatalf("call: %v", err)
	}

	var parsed map[string]string
	if err := json.Unmarshal(result, &parsed); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if parsed["status"] != "ok" {
		t.Errorf("result status = %s", parsed["status"])
	}

	// Verify a message was sent.
	if len(mt.sent) != 1 {
		t.Fatalf("sent %d messages, want 1", len(mt.sent))
	}

	var sentReq jsonRPCRequest
	if err := json.Unmarshal(mt.sent[0], &sentReq); err != nil {
		t.Fatalf("unmarshal sent: %v", err)
	}
	if sentReq.JSONRPC != "2.0" {
		t.Errorf("sent jsonrpc = %s", sentReq.JSONRPC)
	}
	if sentReq.Method != "test/method" {
		t.Errorf("sent method = %s", sentReq.Method)
	}
}

func TestConnection_Call_SendError(t *testing.T) {
	mt := &mockTransport{
		sendErr: fmt.Errorf("send failed"),
	}
	conn := &Connection{Name: "test", transport: mt}

	_, err := conn.call(context.Background(), "test/method", nil)
	if err == nil {
		t.Fatal("expected error from send failure")
	}
}

func TestConnection_Call_ReceiveError(t *testing.T) {
	mt := &mockTransport{
		recvErr: fmt.Errorf("recv failed"),
	}
	conn := &Connection{Name: "test", transport: mt}

	_, err := conn.call(context.Background(), "test/method", nil)
	if err == nil {
		t.Fatal("expected error from receive failure")
	}
}

func TestConnection_Call_InvalidResponseJSON(t *testing.T) {
	mt := &mockTransport{
		responses: []json.RawMessage{
			json.RawMessage(`not valid json`),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	_, err := conn.call(context.Background(), "test/method", nil)
	if err == nil {
		t.Fatal("expected error from invalid JSON response")
	}
}

func TestConnection_Call_RPCError(t *testing.T) {
	expectedID := int64(0)
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeErrorResponse(expectedID, -32601, "method not found"),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	_, err := conn.call(context.Background(), "nonexistent", nil)
	if err == nil {
		t.Fatal("expected RPC error")
	}
	if got := err.Error(); got != "mcp rpc error -32601: method not found" {
		t.Errorf("error = %q", got)
	}
}

func TestConnection_Call_ContextTimeoutDoesNotCloseConnection(t *testing.T) {
	qt := newQueuedTransport()
	conn := &Connection{Name: "test", transport: qt}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := conn.call(ctx, "test/method", nil)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if err != context.DeadlineExceeded {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("call should return promptly after timeout, took %v", elapsed)
	}
	if qt.closed {
		t.Fatal("per-call timeout should not close transport")
	}
	if conn.receiverErr() != nil {
		t.Fatalf("timeout should not poison the connection, got receiver error %v", conn.receiverErr())
	}
}

func TestConnection_Call_TimeoutDropsLateResponseAndAllowsNextCall(t *testing.T) {
	qt := newQueuedTransport()
	conn := &Connection{Name: "test", transport: qt}

	ctx1, cancel1 := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel1()
	_, err := conn.call(ctx1, "slow/method", nil)
	if err == nil {
		t.Fatal("expected timeout on first call")
	}

	firstID := qt.sentID(t, 0)
	qt.recv <- makeResponse(firstID, map[string]string{"status": "late"})

	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	resultCh := make(chan struct {
		result json.RawMessage
		err    error
	}, 1)
	go func() {
		result, err := conn.call(ctx2, "next/method", nil)
		resultCh <- struct {
			result json.RawMessage
			err    error
		}{result: result, err: err}
	}()

	deadline := time.Now().Add(time.Second)
	var secondID int64
	for time.Now().Before(deadline) {
		qt.mu.Lock()
		if len(qt.sent) >= 2 {
			var req jsonRPCRequest
			_ = json.Unmarshal(qt.sent[1], &req)
			secondID = req.ID
			qt.mu.Unlock()
			break
		}
		qt.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	if secondID == 0 {
		t.Fatal("second request was not sent")
	}

	qt.recv <- makeResponse(secondID, map[string]string{"status": "ok"})

	res := <-resultCh
	if res.err != nil {
		t.Fatalf("second call failed: %v", res.err)
	}
	var parsed map[string]string
	if err := json.Unmarshal(res.result, &parsed); err != nil {
		t.Fatalf("unmarshal second result: %v", err)
	}
	if parsed["status"] != "ok" {
		t.Fatalf("status = %q, want ok", parsed["status"])
	}
	if qt.closed {
		t.Fatal("late response should not force connection closure")
	}
}

// --- Connection.initialize tests ---

func TestConnection_Initialize_Success(t *testing.T) {
	// initialize calls call() which increments nextID; then sends a notification (another send).
	expectedID := int64(0)

	initResult := map[string]any{
		"protocolVersion": "2024-11-05",
		"serverInfo": map[string]string{
			"name":    "mock-server",
			"version": "1.2.3",
		},
	}
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, initResult),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.initialize(context.Background())
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}

	if conn.ServerName != "mock-server" {
		t.Errorf("ServerName = %q", conn.ServerName)
	}
	if conn.ServerVersion != "1.2.3" {
		t.Errorf("ServerVersion = %q", conn.ServerVersion)
	}

	// Should have sent 2 messages: the initialize request + the notifications/initialized notification.
	if len(mt.sent) != 2 {
		t.Fatalf("sent %d messages, want 2", len(mt.sent))
	}
}

func TestConnection_Initialize_ErrorResponse(t *testing.T) {
	expectedID := int64(0)
	mt := &mockTransport{
		responses: []json.RawMessage{
			makeErrorResponse(expectedID, -32600, "bad request"),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.initialize(context.Background())
	if err == nil {
		t.Fatal("expected initialize error")
	}
}

func TestConnection_Initialize_MalformedServerInfo(t *testing.T) {
	// If serverInfo is missing or malformed, initialize should still succeed
	// (it ignores unmarshal errors for the info struct).
	expectedID := int64(0)

	mt := &mockTransport{
		responses: []json.RawMessage{
			makeResponse(expectedID, map[string]string{"protocolVersion": "2024-11-05"}),
		},
	}
	conn := &Connection{Name: "test", transport: mt}

	err := conn.initialize(context.Background())
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	// ServerName/Version should remain zero-valued since serverInfo wasn't present.
	if conn.ServerName != "" {
		t.Errorf("ServerName = %q, want empty", conn.ServerName)
	}
}
