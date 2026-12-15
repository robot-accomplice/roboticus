package wallet

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// ERC20TransferTopic is keccak256("Transfer(address,address,uint256)"), the topic0 of every
// ERC-20 Transfer log. It is part of the ERC-20 standard, not a tunable.
const ERC20TransferTopic = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"

// ErrPaymentNotVerified marks a payment the chain does not confirm. The message says which check
// failed; the caller records it.
var ErrPaymentNotVerified = errors.New("payment not verified on chain")

// VerifiedTransfer is what the chain says one transaction paid to a recipient in USDC.
type VerifiedTransfer struct {
	TxHash        string `json:"tx_hash"`
	Token         string `json:"token"`
	To            string `json:"to"`
	BaseUnits     int64  `json:"base_units"`
	BlockNumber   uint64 `json:"block_number"`
	Confirmations uint64 `json:"confirmations"`
}

// TransferVerifier checks a claimed USDC payment against the chain: the receipt succeeded, the
// USDC contract logged Transfers to the recipient for the exact amount, and the block has enough
// confirmations. A caller's own claim of amount or recipient is never used as proof.
type TransferVerifier struct {
	rpcURL           string
	usdc             string
	minConfirmations uint64
}

// NewTransferVerifier builds a verifier, or refuses a configuration that cannot verify anything.
func NewTransferVerifier(rpcURL, usdcAddress string, minConfirmations uint64) (*TransferVerifier, error) {
	if strings.TrimSpace(rpcURL) == "" {
		return nil, errors.New("wallet: payment verification needs wallet.rpc_url")
	}
	if err := ValidateAddress(usdcAddress); err != nil {
		return nil, fmt.Errorf("wallet: payment verification needs a valid wallet.usdc_address: %w", err)
	}
	if minConfirmations == 0 {
		return nil, errors.New("wallet: payment verification needs at least 1 confirmation")
	}
	return &TransferVerifier{rpcURL: rpcURL, usdc: strings.ToLower(usdcAddress), minConfirmations: minConfirmations}, nil
}

// VerifyUSDCTransfer returns the verified transfer when txHash paid exactly baseUnits of USDC to
// recipient, or an error wrapping ErrPaymentNotVerified that names the failed check.
func (v *TransferVerifier) VerifyUSDCTransfer(ctx context.Context, txHash, recipient string, baseUnits int64) (VerifiedTransfer, error) {
	if !isTxHash(txHash) {
		return VerifiedTransfer{}, fmt.Errorf("%w: tx hash must be 0x and 64 hex characters", ErrPaymentNotVerified)
	}
	if err := ValidateAddress(recipient); err != nil {
		return VerifiedTransfer{}, fmt.Errorf("%w: quote recipient: %v", ErrPaymentNotVerified, err)
	}
	result, err := ethRPCCall(ctx, v.rpcURL, "eth_getTransactionReceipt", []any{txHash})
	if err != nil {
		return VerifiedTransfer{}, fmt.Errorf("wallet: read receipt: %w", err)
	}
	receipt, ok := result.(map[string]any)
	if !ok {
		return VerifiedTransfer{}, fmt.Errorf("%w: no receipt for %s (not mined or unknown)", ErrPaymentNotVerified, txHash)
	}
	if hexUint(receipt["status"]) != 1 {
		return VerifiedTransfer{}, fmt.Errorf("%w: transaction did not succeed (status %v)", ErrPaymentNotVerified, receipt["status"])
	}
	paid, err := usdcPaidTo(receipt["logs"], v.usdc, recipient)
	if err != nil {
		return VerifiedTransfer{}, err
	}
	if !paid.IsInt64() || paid.Int64() != baseUnits {
		return VerifiedTransfer{}, fmt.Errorf("%w: transaction paid %s USDC base units to the recipient, quote is %d", ErrPaymentNotVerified, paid, baseUnits)
	}
	block := hexUint(receipt["blockNumber"])
	head, err := ethRPCCall(ctx, v.rpcURL, "eth_blockNumber", []any{})
	if err != nil {
		return VerifiedTransfer{}, fmt.Errorf("wallet: read block number: %w", err)
	}
	headBlock := hexUint(head)
	var confirmations uint64
	if block > 0 && headBlock >= block {
		confirmations = headBlock - block + 1
	}
	if confirmations < v.minConfirmations {
		return VerifiedTransfer{}, fmt.Errorf("%w: %d confirmations, need %d", ErrPaymentNotVerified, confirmations, v.minConfirmations)
	}
	return VerifiedTransfer{
		TxHash: strings.ToLower(txHash), Token: v.usdc, To: strings.ToLower(recipient),
		BaseUnits: baseUnits, BlockNumber: block, Confirmations: confirmations,
	}, nil
}

// usdcPaidTo sums the USDC Transfer logs to recipient. Logs from any other contract, and
// Transfers to anyone else, do not count: a fake token that emits a Transfer event proves nothing.
func usdcPaidTo(logs any, usdc, recipient string) (*big.Int, error) {
	list, _ := logs.([]any)
	want := "0x" + strings.Repeat("0", 24) + strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(recipient, "0x"), "0X"))
	total := new(big.Int)
	for _, raw := range list {
		entry, _ := raw.(map[string]any)
		addr, _ := entry["address"].(string)
		topics, _ := entry["topics"].([]any)
		if !strings.EqualFold(addr, usdc) || len(topics) != 3 {
			continue
		}
		t0, _ := topics[0].(string)
		to, _ := topics[2].(string)
		if !strings.EqualFold(t0, ERC20TransferTopic) || !strings.EqualFold(to, want) {
			continue
		}
		data, _ := entry["data"].(string)
		amount, ok := new(big.Int).SetString(strings.TrimPrefix(data, "0x"), 16)
		if !ok {
			return nil, fmt.Errorf("%w: malformed Transfer amount %q", ErrPaymentNotVerified, data)
		}
		total.Add(total, amount)
	}
	return total, nil
}

func isTxHash(s string) bool {
	if len(s) != 66 || !strings.HasPrefix(s, "0x") {
		return false
	}
	for _, c := range s[2:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// hexUint reads a JSON-RPC hex quantity; anything else is 0.
func hexUint(v any) uint64 {
	s, _ := v.(string)
	n, ok := new(big.Int).SetString(strings.TrimPrefix(s, "0x"), 16)
	if !ok || !n.IsUint64() {
		return 0
	}
	return n.Uint64()
}
