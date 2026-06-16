package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWallet_AllocatePendingNonceLocked_AdvancesLocally(t *testing.T) {
	lookups := 0
	srv := mockRPCServer(t, func(method string, params []any) (any, error) {
		if method != "eth_getTransactionCount" {
			return nil, fmt.Errorf("unexpected method: %s", method)
		}
		if len(params) != 2 || params[1] != "pending" {
			return nil, fmt.Errorf("nonce lookup used params %v, want pending tag", params)
		}
		lookups++
		return "0x5", nil
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	w.txMu.Lock()
	defer w.txMu.Unlock()
	first, err := w.allocatePendingNonceLocked()
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.allocatePendingNonceLocked()
	if err != nil {
		t.Fatal(err)
	}

	if first != 5 || second != 6 {
		t.Fatalf("allocated nonces = %d, %d; want 5, 6", first, second)
	}
	if lookups != 2 {
		t.Fatalf("pending nonce lookups = %d, want 2", lookups)
	}
}

func TestWallet_SendTransactionWithParams_ImplicitNonceUsesPendingAllocator(t *testing.T) {
	var nonceLookupTags []any
	sendCount := 0
	srv := mockRPCServer(t, func(method string, params []any) (any, error) {
		switch method {
		case "eth_getTransactionCount":
			if len(params) != 2 {
				return nil, fmt.Errorf("bad nonce params: %v", params)
			}
			nonceLookupTags = append(nonceLookupTags, params[1])
			return "0x2", nil
		case "eth_sendRawTransaction":
			sendCount++
			return fmt.Sprintf("0xtxhash%d", sendCount), nil
		default:
			return nil, fmt.Errorf("unexpected method: %s", method)
		}
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL, ChainID: 1})
	for i := 0; i < 2; i++ {
		_, err := w.SendTransactionWithParams(
			"0xd8dA6BF26964aF9D7eEd9e03E53415D37aA96045",
			big.NewInt(1000),
			nil,
			TxParams{GasLimit: 21000},
		)
		if err != nil {
			t.Fatal(err)
		}
	}

	if sendCount != 2 {
		t.Fatalf("send count = %d, want 2", sendCount)
	}
	for _, tag := range nonceLookupTags {
		if tag != "pending" {
			t.Fatalf("implicit send used nonce tag %v, want pending", tag)
		}
	}
}

func TestWallet_SendTransactionWithParams_SerializesConcurrentImplicitSends(t *testing.T) {
	var activeSends atomic.Int32
	var overlappingSends atomic.Bool
	enteredSend := make(chan struct{}, 2)
	releaseSend := make(chan struct{})
	srv := mockRPCServer(t, func(method string, params []any) (any, error) {
		switch method {
		case "eth_getTransactionCount":
			if len(params) != 2 || params[1] != "pending" {
				return nil, fmt.Errorf("nonce lookup used params %v, want pending tag", params)
			}
			return "0x10", nil
		case "eth_sendRawTransaction":
			if activeSends.Add(1) > 1 {
				overlappingSends.Store(true)
			}
			enteredSend <- struct{}{}
			<-releaseSend
			activeSends.Add(-1)
			return "0xtxhash", nil
		default:
			return nil, fmt.Errorf("unexpected method: %s", method)
		}
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL, ChainID: 1})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := w.SendTransactionWithParams(
				"0xd8dA6BF26964aF9D7eEd9e03E53415D37aA96045",
				big.NewInt(1000),
				nil,
				TxParams{GasLimit: 21000},
			)
			errs <- err
		}()
	}
	<-enteredSend
	close(releaseSend)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if overlappingSends.Load() {
		t.Fatal("concurrent implicit sends overlapped; wallet send seam must serialize nonce allocation through broadcast")
	}
}

func TestWallet_EthCall_Success(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_call" {
			return "0xdeadbeef", nil
		}
		return nil, fmt.Errorf("unexpected")
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	result, err := w.EthCall("0xcontract", "0xdata")
	if err != nil {
		t.Fatal(err)
	}
	if result != "0xdeadbeef" {
		t.Errorf("result = %q", result)
	}
}

func TestWallet_EthCall_BadType(t *testing.T) {
	srv := mockRPCServer(t, func(_ string, _ []any) (any, error) {
		return 42, nil
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	_, err := w.EthCall("0xto", "0xdata")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestWallet_SendRawTransaction_Success(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_sendRawTransaction" {
			return "0xabcdef1234567890", nil
		}
		return nil, fmt.Errorf("unexpected")
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	hash, err := w.SendRawTransaction("0x02deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	if hash != "0xabcdef1234567890" {
		t.Errorf("hash = %q", hash)
	}
}

func TestWallet_SendRawTransaction_BadType(t *testing.T) {
	srv := mockRPCServer(t, func(_ string, _ []any) (any, error) {
		return 123, nil
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	_, err := w.SendRawTransaction("0x02dead")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestWallet_SendTransaction_NoRPC(t *testing.T) {
	w, _ := NewWallet(WalletConfig{})
	_, err := w.SendTransaction("0xto", big.NewInt(1), nil)
	if err == nil {
		t.Fatal("expected error with no RPC")
	}
}

func TestWallet_SendTransactionWithParams_Success(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		switch method {
		case "eth_sendRawTransaction":
			return "0xtxhash123", nil
		default:
			return nil, fmt.Errorf("unexpected method: %s", method)
		}
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL, ChainID: 1})
	hash, err := w.SendTransactionWithParams(
		"0xd8dA6BF26964aF9D7eEd9e03E53415D37aA96045",
		big.NewInt(1000),
		nil,
		TxParams{Nonce: NonceVal(1), GasLimit: 21000},
	)
	if err != nil {
		t.Fatal(err)
	}
	if hash != "0xtxhash123" {
		t.Errorf("hash = %q", hash)
	}
}

func TestWallet_RpcCall_InvalidURL(t *testing.T) {
	w, _ := NewWallet(WalletConfig{RPCURL: "http://127.0.0.1:1"}) // unlikely to be listening
	_, err := w.rpcCall("eth_blockNumber", []any{})
	if err == nil {
		t.Fatal("expected error for unreachable URL")
	}
}

func TestWallet_RpcCall_BadJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	_, err := w.rpcCall("eth_test", []any{})
	if err == nil {
		t.Fatal("expected error for bad JSON response")
	}
	if !strings.Contains(err.Error(), "decoding RPC response") {
		t.Errorf("error = %q", err)
	}
}

func TestWallet_RpcCallContext_RespectsCancellation(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		select {
		case <-r.Context().Done():
		case <-releaseRequest:
		}
	}))
	defer srv.Close()
	defer close(releaseRequest)

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := w.rpcCallContext(ctx, "eth_blockNumber", []any{})
		errCh <- err
	}()

	select {
	case <-requestStarted:
	case <-time.After(time.Second):
		t.Fatal("RPC request did not reach server")
	}
	cancel()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected cancellation error")
		}
		if !strings.Contains(err.Error(), context.Canceled.Error()) {
			t.Fatalf("error = %v, want context cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("RPC call did not return after context cancellation")
	}
}
