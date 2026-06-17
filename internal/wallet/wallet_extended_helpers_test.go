package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ---------------------------------------------------------------------------
// RPC mock helpers
// ---------------------------------------------------------------------------

func mockRPCServer(t *testing.T, handler func(method string, params []any) (any, error)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		result, err := handler(req.Method, req.Params)
		if err != nil {
			resp := map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"error":   map[string]any{"code": -32000, "message": err.Error()},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		resp := map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result":  result,
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
}
