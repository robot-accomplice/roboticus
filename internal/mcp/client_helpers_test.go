// Code organization: test file split by responsibility (~500-line cap).
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// mockTransport is a test double for the Transport interface.
type mockTransport struct {
	mu        sync.Mutex
	sent      []json.RawMessage
	responses []json.RawMessage
	sendErr   error
	recvErr   error
	closeErr  error
	closed    bool
}

type queuedTransport struct {
	mu      sync.Mutex
	sent    []json.RawMessage
	recv    chan json.RawMessage
	closeCh chan struct{}
	closed  bool
}

func newQueuedTransport() *queuedTransport {
	return &queuedTransport{
		recv:    make(chan json.RawMessage, 16),
		closeCh: make(chan struct{}),
	}
}

func (q *queuedTransport) Send(_ context.Context, msg json.RawMessage) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sent = append(q.sent, msg)
	return nil
}

func (q *queuedTransport) Receive(_ context.Context) (json.RawMessage, error) {
	select {
	case msg := <-q.recv:
		return msg, nil
	case <-q.closeCh:
		return nil, fmt.Errorf("closed")
	}
}

func (q *queuedTransport) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closed {
		close(q.closeCh)
		q.closed = true
	}
	return nil
}

func (q *queuedTransport) sentID(t *testing.T, index int) int64 {
	t.Helper()
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.sent) <= index {
		t.Fatalf("sent %d messages, want index %d", len(q.sent), index)
	}
	var req jsonRPCRequest
	if err := json.Unmarshal(q.sent[index], &req); err != nil {
		t.Fatalf("unmarshal sent request: %v", err)
	}
	return req.ID
}

func (m *mockTransport) Send(_ context.Context, msg json.RawMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sendErr != nil {
		return m.sendErr
	}
	m.sent = append(m.sent, msg)
	return nil
}

func (m *mockTransport) Receive(ctx context.Context) (json.RawMessage, error) {
	m.mu.Lock()
	if m.recvErr != nil {
		err := m.recvErr
		m.mu.Unlock()
		return nil, err
	}
	if len(m.responses) == 0 {
		m.mu.Unlock()
		// A real transport's Receive blocks on the underlying stream until a
		// message arrives or the connection is torn down; it never synthesizes
		// an error merely because no bytes are buffered. Mirror that: once the
		// prebuilt responses drain, block until the receive context is
		// cancelled (Connection.Close), then report that cancellation.
		//
		// Returning a synthetic error here instead races Connection.call's
		// post-startReceiver receiverErr() check (client.go): the receiver
		// goroutine delivers the valid result to the buffered pending channel,
		// loops, drains the slice, and sets a bogus receiver error before call()
		// reads the result, making CallTool intermittently fail with
		// "no more responses" under load. queuedTransport blocks for the same
		// reason and is stable.
		<-ctx.Done()
		return nil, ctx.Err()
	}
	resp := m.responses[0]
	m.responses = m.responses[1:]
	var parsed jsonRPCResponse
	if err := json.Unmarshal(resp, &parsed); err == nil && parsed.ID == 0 {
		deadline := time.Now().Add(time.Second)
		for len(m.sent) == 0 && time.Now().Before(deadline) {
			m.mu.Unlock()
			time.Sleep(time.Millisecond)
			m.mu.Lock()
		}
		if len(m.sent) > 0 {
			var req jsonRPCRequest
			if err := json.Unmarshal(m.sent[len(m.sent)-1], &req); err == nil && req.ID != 0 {
				parsed.ID = req.ID
				if rewritten, err := json.Marshal(parsed); err == nil {
					resp = rewritten
				}
			}
		}
	}
	m.mu.Unlock()
	return resp, nil
}

func (m *mockTransport) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return m.closeErr
}

// helper to build a JSON-RPC success response with an arbitrary ID.
func makeResponse(id int64, result any) json.RawMessage {
	resultBytes, _ := json.Marshal(result)
	resp := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, id, string(resultBytes))
	return json.RawMessage(resp)
}

// helper to build a JSON-RPC error response.
func makeErrorResponse(id int64, code int, message string) json.RawMessage {
	resp := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":%d,"message":%q}}`, id, code, message)
	return json.RawMessage(resp)
}
