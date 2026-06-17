package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"fmt"
	"math/big"
	"strings"
	"testing"
)

func TestWallet_GetBalance_Success(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_getBalance" {
			return "0xde0b6b3a7640000", nil // 1 ETH in wei
		}
		return nil, fmt.Errorf("unexpected method %s", method)
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	bal, err := w.GetBalance()
	if err != nil {
		t.Fatal(err)
	}
	expected := new(big.Int)
	expected.SetString("de0b6b3a7640000", 16)
	if bal.Cmp(expected) != 0 {
		t.Errorf("balance = %s, want %s", bal, expected)
	}
}

func TestWallet_GetBalance_NoRPC(t *testing.T) {
	w, _ := NewWallet(WalletConfig{})
	_, err := w.GetBalance()
	if err == nil {
		t.Fatal("expected error with no RPC URL")
	}
	if !strings.Contains(err.Error(), "no RPC URL") {
		t.Errorf("error = %q", err)
	}
}

func TestWallet_GetBalance_RPCError(t *testing.T) {
	srv := mockRPCServer(t, func(_ string, _ []any) (any, error) {
		return nil, fmt.Errorf("rate limited")
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	_, err := w.GetBalance()
	if err == nil {
		t.Fatal("expected RPC error")
	}
	if !strings.Contains(err.Error(), "rate limited") {
		t.Errorf("error = %q", err)
	}
}

func TestWallet_GetBalance_BadResultType(t *testing.T) {
	srv := mockRPCServer(t, func(_ string, _ []any) (any, error) {
		return 12345, nil // not a string
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	_, err := w.GetBalance()
	if err == nil {
		t.Fatal("expected error for non-string result")
	}
	if !strings.Contains(err.Error(), "unexpected balance type") {
		t.Errorf("error = %q", err)
	}
}

func TestWallet_GetERC20Balance_Success(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_call" {
			return "0x000000000000000000000000000000000000000000000000000000003b9aca00", nil
		}
		return nil, fmt.Errorf("unexpected method")
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	bal, err := w.GetERC20Balance("0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48")
	if err != nil {
		t.Fatal(err)
	}
	expected := big.NewInt(1_000_000_000) // 0x3b9aca00
	if bal.Cmp(expected) != 0 {
		t.Errorf("erc20 balance = %s, want %s", bal, expected)
	}
}

func TestWallet_GetERC20Balance_NoRPC(t *testing.T) {
	w, _ := NewWallet(WalletConfig{})
	_, err := w.GetERC20Balance("0xtoken")
	if err == nil {
		t.Fatal("expected error with no RPC URL")
	}
}

func TestWallet_GetERC20Balance_BadResultType(t *testing.T) {
	srv := mockRPCServer(t, func(_ string, _ []any) (any, error) {
		return 999, nil
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	_, err := w.GetERC20Balance("0xtoken")
	if err == nil {
		t.Fatal("expected error for non-string result")
	}
}

func TestWallet_GetChainID_Success(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_chainId" {
			return "0x2105", nil // 8453
		}
		return nil, fmt.Errorf("unexpected")
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	chainID, err := w.GetChainID()
	if err != nil {
		t.Fatal(err)
	}
	if chainID != 8453 {
		t.Errorf("chainID = %d, want 8453", chainID)
	}
}

func TestWallet_GetChainID_BadType(t *testing.T) {
	srv := mockRPCServer(t, func(_ string, _ []any) (any, error) {
		return true, nil
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	_, err := w.GetChainID()
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestWallet_GetTransactionCount_Success(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_getTransactionCount" {
			return "0x5", nil
		}
		return nil, fmt.Errorf("unexpected")
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	nonce, err := w.GetTransactionCount()
	if err != nil {
		t.Fatal(err)
	}
	if nonce != 5 {
		t.Errorf("nonce = %d, want 5", nonce)
	}
}

func TestWallet_GetPendingTransactionCount_UsesPendingTag(t *testing.T) {
	srv := mockRPCServer(t, func(method string, params []any) (any, error) {
		if method != "eth_getTransactionCount" {
			return nil, fmt.Errorf("unexpected method: %s", method)
		}
		if len(params) != 2 || params[1] != "pending" {
			return nil, fmt.Errorf("nonce lookup used params %v, want pending tag", params)
		}
		return "0x7", nil
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	nonce, err := w.GetPendingTransactionCount()
	if err != nil {
		t.Fatal(err)
	}
	if nonce != 7 {
		t.Errorf("nonce = %d, want 7", nonce)
	}
}

func TestWallet_GetTransactionCount_BadType(t *testing.T) {
	srv := mockRPCServer(t, func(_ string, _ []any) (any, error) {
		return []string{"bad"}, nil
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	_, err := w.GetTransactionCount()
	if err == nil {
		t.Fatal("expected error")
	}
}
