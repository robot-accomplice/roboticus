package wallet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// eth_rpc.go is the single JSON-RPC 2.0 seam for EVM endpoints. Wallet and
// EVMSubmitter both call ethRPCCall so request shaping, the monotonic request
// id, the timeout, the response-size cap, and error decoding live in exactly
// one place. Before this seam the two had near-identical copies and
// EVMSubmitter pinned a static id:1 (every request looked like the same call to
// the upstream node).

const (
	// ethRPCTimeout bounds a single JSON-RPC call.
	ethRPCTimeout = 15 * time.Second
	// ethRPCMaxResponseBytes caps the RPC response body read to avoid an
	// unbounded read from a hostile or misbehaving endpoint.
	ethRPCMaxResponseBytes = 64 * 1024
)

// ethRPCCall performs one JSON-RPC 2.0 call against an EVM endpoint and returns
// the decoded result. The request id is drawn from the process-wide monotonic
// counter so concurrent/sequential calls are distinguishable upstream. Callers
// wrap the returned error with their own domain prefix.
func ethRPCCall(ctx context.Context, rpcURL, method string, params []any) (any, error) {
	if rpcURL == "" {
		return nil, fmt.Errorf("no RPC URL configured")
	}

	reqBody := map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcRequestID.Add(1),
		"method":  method,
		"params":  params,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshaling RPC request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcURL, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("creating RPC request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: ethRPCTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("RPC request to %s failed: %w", rpcURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, ethRPCMaxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("reading RPC response: %w", err)
	}

	var rpcResp struct {
		Result any `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return nil, fmt.Errorf("decoding RPC response: %w", err)
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("RPC error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}

	return rpcResp.Result, nil
}
