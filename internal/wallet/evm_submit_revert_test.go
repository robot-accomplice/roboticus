package wallet

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestWaitForReceipt_RevertedIsError pins the v1.2.0 audit fix: a transaction
// that is mined but REVERTS on-chain (receipt status 0) must be surfaced as an
// error, not silently treated as a successful payment.
func TestWaitForReceipt_RevertedIsError(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_getTransactionReceipt" {
			return map[string]any{"status": "0x0", "blockNumber": "0x10", "gasUsed": "0x5208"}, nil
		}
		return nil, fmt.Errorf("unexpected method %s", method)
	})
	defer srv.Close()

	s := NewEVMSubmitter(srv.URL, 8453)
	receipt, err := s.WaitForReceipt(context.Background(), "0xabc", 10*time.Second)
	if err == nil {
		t.Fatal("a reverted (status 0) receipt must be returned as an error")
	}
	if receipt == nil || receipt.Status != 0 {
		t.Fatalf("the reverted receipt should still be returned for inspection; got %+v", receipt)
	}
}

func TestWaitForReceipt_SuccessIsOK(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_getTransactionReceipt" {
			return map[string]any{"status": "0x1", "blockNumber": "0x10", "gasUsed": "0x5208"}, nil
		}
		return nil, fmt.Errorf("unexpected method %s", method)
	})
	defer srv.Close()

	s := NewEVMSubmitter(srv.URL, 8453)
	receipt, err := s.WaitForReceipt(context.Background(), "0xabc", 10*time.Second)
	if err != nil {
		t.Fatalf("a status-1 receipt must succeed: %v", err)
	}
	if receipt.Status != 1 {
		t.Fatalf("status = %d, want 1", receipt.Status)
	}
}
