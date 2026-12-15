package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	testUSDC      = "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
	testRecipient = "0x1111111111111111111111111111111111111111"
	testOther     = "0x2222222222222222222222222222222222222222"
	testTx        = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func transferLog(token, to string, baseUnits int64) map[string]any {
	return map[string]any{
		"address": token,
		"topics": []any{ERC20TransferTopic,
			"0x000000000000000000000000" + strings.TrimPrefix(testOther, "0x"),
			"0x000000000000000000000000" + strings.TrimPrefix(to, "0x")},
		"data": fmt.Sprintf("0x%064x", baseUnits),
	}
}

// chainServer answers eth_getTransactionReceipt with receipt and eth_blockNumber with head.
func chainServer(t *testing.T, receipt map[string]any, head uint64) string {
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
			if receipt != nil {
				result = receipt
			}
		case "eth_blockNumber":
			result = fmt.Sprintf("0x%x", head)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A payment is proven only by what the chain recorded: a successful receipt in which the real
// USDC contract moved the exact quoted amount to the quote's recipient, buried under enough blocks.
// Each case breaks one of those, and each must be refused.
func TestVerifyUSDCTransfer(t *testing.T) {
	const quote = 10_000_000
	good := func() map[string]any {
		return map[string]any{"status": "0x1", "blockNumber": "0x64", "logs": []any{transferLog(testUSDC, testRecipient, quote)}}
	}
	cases := map[string]struct {
		receipt map[string]any
		head    uint64
		ok      bool
	}{
		"paid and confirmed":    {good(), 0x66, true},
		"not mined":             {nil, 0x66, false},
		"reverted":              {map[string]any{"status": "0x0", "blockNumber": "0x64", "logs": []any{transferLog(testUSDC, testRecipient, quote)}}, 0x66, false},
		"fake token":            {map[string]any{"status": "0x1", "blockNumber": "0x64", "logs": []any{transferLog(testOther, testRecipient, quote)}}, 0x66, false},
		"paid someone else":     {map[string]any{"status": "0x1", "blockNumber": "0x64", "logs": []any{transferLog(testUSDC, testOther, quote)}}, 0x66, false},
		"underpaid":             {map[string]any{"status": "0x1", "blockNumber": "0x64", "logs": []any{transferLog(testUSDC, testRecipient, quote-1)}}, 0x66, false},
		"too few confirmations": {good(), 0x65, false},
		"split payment adds up": {map[string]any{"status": "0x1", "blockNumber": "0x64", "logs": []any{transferLog(testUSDC, testRecipient, 4_000_000), transferLog(testUSDC, testRecipient, 6_000_000)}}, 0x66, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			v, err := NewTransferVerifier(chainServer(t, tc.receipt, tc.head), testUSDC, 3)
			if err != nil {
				t.Fatal(err)
			}
			got, err := v.VerifyUSDCTransfer(context.Background(), testTx, testRecipient, quote)
			if tc.ok {
				if err != nil || got.BaseUnits != quote || got.Confirmations < 3 {
					t.Fatalf("got %+v, %v; want a verified transfer", got, err)
				}
				return
			}
			if !errors.Is(err, ErrPaymentNotVerified) {
				t.Fatalf("err = %v, want ErrPaymentNotVerified", err)
			}
		})
	}
}

// A verifier that cannot check anything must not be built: the guard then refuses every payment
// instead of accepting claims it never checked.
func TestNewTransferVerifierRefusesAnIncompleteConfig(t *testing.T) {
	for name, args := range map[string][3]any{
		"no rpc url":         {"", testUSDC, uint64(3)},
		"no usdc address":    {"http://rpc", "", uint64(3)},
		"zero confirmations": {"http://rpc", testUSDC, uint64(0)},
	} {
		if _, err := NewTransferVerifier(args[0].(string), args[1].(string), args[2].(uint64)); err == nil {
			t.Errorf("%s: verifier built, want an error", name)
		}
	}
}
