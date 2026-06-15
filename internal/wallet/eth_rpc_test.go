package wallet

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestEthRPCCall_MonotonicID is the WHY this seam exists: EVMSubmitter used to
// pin id:1 on every request, so an upstream node (or a debugging operator) could
// not distinguish one eth call from the next. The shared seam draws a monotonic
// id; this test proves two consecutive calls carry DIFFERENT ids.
func TestEthRPCCall_MonotonicID(t *testing.T) {
	var ids []float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(body, &req)
		ids = append(ids, req["id"].(float64))
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":"0x1"}`))
	}))
	defer srv.Close()

	ctx := context.Background()
	if _, err := ethRPCCall(ctx, srv.URL, "eth_chainId", nil); err != nil {
		t.Fatalf("call 1: %v", err)
	}
	if _, err := ethRPCCall(ctx, srv.URL, "eth_chainId", nil); err != nil {
		t.Fatalf("call 2: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(ids))
	}
	if ids[0] == ids[1] {
		t.Errorf("request ids not monotonic: both %v (the static-id regression)", ids[0])
	}
}

// TestEthRPCCall_SurfacesRPCError verifies a JSON-RPC error object becomes a Go
// error rather than a nil result a caller might mistake for success.
func TestEthRPCCall_SurfacesRPCError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32000,"message":"nonce too low"}}`))
	}))
	defer srv.Close()

	_, err := ethRPCCall(context.Background(), srv.URL, "eth_sendRawTransaction", []any{"0x"})
	if err == nil {
		t.Fatal("expected an error for an RPC error response, got nil")
	}
}

// TestEthRPCCall_NoURL guards the empty-URL fast fail (callers wrap this with
// their own prefix).
func TestEthRPCCall_NoURL(t *testing.T) {
	if _, err := ethRPCCall(context.Background(), "", "eth_chainId", nil); err == nil {
		t.Fatal("expected an error for an empty RPC URL")
	}
}
