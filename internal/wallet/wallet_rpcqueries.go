// Code organization: part of package wallet, split from wallet.go (~500-line cap).
package wallet

import (
	"context"
	"fmt"
	"math/big"
	"strings"
)

// GetBalance queries the native balance via JSON-RPC.
func (w *Wallet) GetBalance() (*big.Int, error) {
	return w.GetBalanceWithContext(context.Background())
}

// GetBalanceWithContext queries the native balance via JSON-RPC.
func (w *Wallet) GetBalanceWithContext(ctx context.Context) (*big.Int, error) {
	if w.cfg.RPCURL == "" {
		return nil, fmt.Errorf("wallet: no RPC URL configured")
	}

	result, err := w.rpcCallContext(ctx, "eth_getBalance", []any{w.address, "latest"})
	if err != nil {
		return nil, err
	}

	hexVal, ok := result.(string)
	if !ok {
		return nil, fmt.Errorf("wallet: unexpected balance type")
	}

	balance := new(big.Int)
	balance.SetString(strings.TrimPrefix(hexVal, "0x"), 16)
	return balance, nil
}

func (w *Wallet) rpcCall(method string, params []any) (any, error) {
	return w.rpcCallContext(context.Background(), method, params)
}

func (w *Wallet) rpcCallContext(ctx context.Context, method string, params []any) (any, error) {
	if w.cfg.RPCURL == "" {
		return nil, fmt.Errorf("wallet: no RPC URL configured")
	}
	result, err := ethRPCCall(ctx, w.cfg.RPCURL, method, params)
	if err != nil {
		return nil, fmt.Errorf("wallet: %w", err)
	}
	return result, nil
}

// GetERC20Balance queries the balance of an ERC-20 token.
func (w *Wallet) GetERC20Balance(tokenContract string) (*big.Int, error) {
	return w.GetERC20BalanceWithContext(context.Background(), tokenContract)
}

// GetERC20BalanceWithContext queries the balance of an ERC-20 token.
func (w *Wallet) GetERC20BalanceWithContext(ctx context.Context, tokenContract string) (*big.Int, error) {
	if w.cfg.RPCURL == "" {
		return nil, fmt.Errorf("wallet: no RPC URL configured")
	}

	// ERC-20 balanceOf(address) selector = 0x70a08231 + padded address.
	addrPadded := fmt.Sprintf("000000000000000000000000%s", strings.TrimPrefix(w.address, "0x"))
	callData := "0x70a08231" + addrPadded

	result, err := w.rpcCallContext(ctx, "eth_call", []any{
		map[string]string{
			"to":   tokenContract,
			"data": callData,
		},
		"latest",
	})
	if err != nil {
		return nil, err
	}

	hexVal, ok := result.(string)
	if !ok {
		return nil, fmt.Errorf("wallet: unexpected token balance type")
	}

	balance := new(big.Int)
	balance.SetString(strings.TrimPrefix(hexVal, "0x"), 16)
	return balance, nil
}

// GetChainID queries the current chain ID.
func (w *Wallet) GetChainID() (uint64, error) {
	return w.GetChainIDWithContext(context.Background())
}

// GetChainIDWithContext queries the current chain ID.
func (w *Wallet) GetChainIDWithContext(ctx context.Context) (uint64, error) {
	result, err := w.rpcCallContext(ctx, "eth_chainId", []any{})
	if err != nil {
		return 0, err
	}
	hexVal, ok := result.(string)
	if !ok {
		return 0, fmt.Errorf("wallet: unexpected chainId type")
	}
	chainID := new(big.Int)
	chainID.SetString(strings.TrimPrefix(hexVal, "0x"), 16)
	return chainID.Uint64(), nil
}

// GetTransactionCount returns the nonce for the wallet address.
func (w *Wallet) GetTransactionCount() (uint64, error) {
	return w.GetTransactionCountWithContext(context.Background())
}

// GetTransactionCountWithContext returns the mined nonce for the wallet address.
func (w *Wallet) GetTransactionCountWithContext(ctx context.Context) (uint64, error) {
	return w.transactionCount(ctx, "latest")
}

// GetPendingTransactionCount returns the next nonce including pending mempool transactions.
func (w *Wallet) GetPendingTransactionCount() (uint64, error) {
	return w.GetPendingTransactionCountWithContext(context.Background())
}

// GetPendingTransactionCountWithContext returns the next nonce including pending mempool transactions.
func (w *Wallet) GetPendingTransactionCountWithContext(ctx context.Context) (uint64, error) {
	return w.transactionCount(ctx, "pending")
}

func (w *Wallet) transactionCount(ctx context.Context, tag string) (uint64, error) {
	result, err := w.rpcCallContext(ctx, "eth_getTransactionCount", []any{w.address, tag})
	if err != nil {
		return 0, err
	}
	hexVal, ok := result.(string)
	if !ok {
		return 0, fmt.Errorf("wallet: unexpected nonce type")
	}
	nonce := new(big.Int)
	nonce.SetString(strings.TrimPrefix(hexVal, "0x"), 16)
	return nonce.Uint64(), nil
}

func (w *Wallet) allocatePendingNonceLocked() (uint64, error) {
	return w.allocatePendingNonceLockedWithContext(context.Background())
}

func (w *Wallet) allocatePendingNonceLockedWithContext(ctx context.Context) (uint64, error) {
	chainNonce, err := w.GetPendingTransactionCountWithContext(ctx)
	if err != nil {
		return 0, err
	}
	if !w.pendingNonceReady || chainNonce > w.nextPendingNonce {
		w.nextPendingNonce = chainNonce
	}
	nonce := w.nextPendingNonce
	w.nextPendingNonce++
	w.pendingNonceReady = true
	return nonce, nil
}

// ValidateAddress checks that addr is a valid Ethereum address: "0x" prefix + 40 hex chars.
func ValidateAddress(addr string) error {
	if len(addr) != 42 {
		return fmt.Errorf("wallet: address must be 42 characters (got %d)", len(addr))
	}
	if !strings.HasPrefix(addr, "0x") && !strings.HasPrefix(addr, "0X") {
		return fmt.Errorf("wallet: address must start with 0x")
	}
	for _, c := range addr[2:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return fmt.Errorf("wallet: address contains invalid hex character: %c", c)
		}
	}
	return nil
}

// EthCall performs a read-only contract call and returns the hex result.
func (w *Wallet) EthCall(to string, data string) (string, error) {
	return w.EthCallWithContext(context.Background(), to, data)
}

// EthCallWithContext performs a read-only contract call and returns the hex result.
func (w *Wallet) EthCallWithContext(ctx context.Context, to string, data string) (string, error) {
	result, err := w.rpcCallContext(ctx, "eth_call", []any{
		map[string]string{"to": to, "data": data},
		"latest",
	})
	if err != nil {
		return "", err
	}
	hexVal, ok := result.(string)
	if !ok {
		return "", fmt.Errorf("wallet: unexpected eth_call result type")
	}
	return hexVal, nil
}
