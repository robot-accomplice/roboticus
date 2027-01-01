// Package wallettest provides a fake EVM chain for tests of code that verifies payments.
package wallettest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/wallet"
)

// Package-level addresses for a fake chain. They are valid in form and own nothing.
const (
	FakeUSDCAddress = "0x00000000000000000000000000000000000000c1"
	FakePayee       = "0x00000000000000000000000000000000000000e1"
)

// FakeUSDCChainConfig returns a config whose wallet RPC is a fake chain on which every
// transaction is a confirmed USDC transfer of baseUnits to FakePayee. Payment verification then
// runs its real checks against it.
func FakeUSDCChainConfig(t testing.TB, baseUnits int64) *core.Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var result any
		switch req.Method {
		case "eth_getTransactionReceipt":
			result = map[string]any{"status": "0x1", "blockNumber": "0x10", "logs": []any{map[string]any{
				"address": FakeUSDCAddress,
				"topics": []any{wallet.ERC20TransferTopic,
					"0x" + strings.Repeat("0", 64),
					"0x" + strings.Repeat("0", 24) + strings.TrimPrefix(FakePayee, "0x")},
				"data": fmt.Sprintf("0x%064x", baseUnits),
			}}}
		case "eth_blockNumber":
			result = "0x20"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return &core.Config{Wallet: core.WalletConfig{RPCURL: srv.URL, USDCAddress: FakeUSDCAddress, PaymentConfirmations: 3}}
}
