// Code organization: part of package wallet, split from wallet.go (~500-line cap).
package wallet

import (
	"context"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/sha3"
)

// addressLen is the byte length of an EVM address.
const addressLen = 20

// TxParams holds optional EIP-1559 transaction parameters.
// Nil/zero values cause defaults to be used.
type TxParams struct {
	Nonce                *uint64  // nil = fetch from chain; use NonceVal() helper
	MaxPriorityFeePerGas *big.Int // nil = 1 gwei
	MaxFeePerGas         *big.Int // nil = 30 gwei
	GasLimit             uint64   // 0 = 21000 (ETH) or 100000 (contract call)
}

// NonceVal returns a TxParams-compatible nonce pointer.
func NonceVal(n uint64) *uint64 { return &n }

// SendTransaction builds, signs, and broadcasts an EIP-1559 transaction.
func (w *Wallet) SendTransaction(to string, value *big.Int, data []byte) (string, error) {
	return w.SendTransactionWithParamsContext(context.Background(), to, value, data, TxParams{})
}

// SendTransactionWithParams builds, signs, and broadcasts an EIP-1559 transaction
// with explicit gas parameters.
func (w *Wallet) SendTransactionWithParams(to string, value *big.Int, data []byte, params TxParams) (string, error) {
	return w.SendTransactionWithParamsContext(context.Background(), to, value, data, params)
}

// SendTransactionWithParamsContext builds, signs, and broadcasts an EIP-1559 transaction
// with explicit gas parameters.
func (w *Wallet) SendTransactionWithParamsContext(ctx context.Context, to string, value *big.Int, data []byte, params TxParams) (string, error) {
	if w.cfg.RPCURL == "" {
		return "", fmt.Errorf("wallet: no RPC URL")
	}

	w.txMu.Lock()
	defer w.txMu.Unlock()

	// allocatePendingNonce optimistically advances nextPendingNonce. If the tx
	// is never broadcast (build/sign error or a transient send failure) that
	// nonce is consumed by nobody, leaving the local counter one ahead of chain
	// — and because the reset guard only re-syncs when chain is AHEAD of local,
	// the gap is permanent and every later send signs a future nonce that never
	// mines (wallet wedged until restart). txMu is held for the whole function,
	// so nextPendingNonce is still exactly allocatedNonce+1 at any failure
	// below: roll the reservation back unless the broadcast was accepted.
	allocated := false
	allocatedNonce := uint64(0)
	broadcastAccepted := false
	defer func() {
		if allocated && !broadcastAccepted && w.nextPendingNonce == allocatedNonce+1 {
			w.nextPendingNonce--
		}
	}()

	nonceSource := "explicit"
	if params.Nonce == nil {
		nonce, err := w.allocatePendingNonceLockedWithContext(ctx)
		if err != nil {
			return "", fmt.Errorf("wallet: fetching pending nonce: %w", err)
		}
		params.Nonce = NonceVal(nonce)
		nonceSource = "pending"
		allocated = true
		allocatedNonce = nonce
	}

	sendValue := value
	if sendValue == nil {
		sendValue = new(big.Int)
	}

	raw, err := w.BuildSignedTx(to, sendValue, data, params)
	if err != nil {
		return "", err
	}

	txHash, err := w.SendRawTransactionWithContext(ctx, "0x"+hex.EncodeToString(raw))
	if err != nil {
		return "", fmt.Errorf("wallet: send failed: %w", err)
	}
	broadcastAccepted = true // the nonce is now in flight; keep the advance

	log.Info().
		Str("to", to).
		Str("value", sendValue.String()).
		Int("data_len", len(data)).
		Uint64("nonce", *params.Nonce).
		Str("nonce_source", nonceSource).
		Str("tx_hash", txHash).
		Msg("wallet: EIP-1559 transaction sent")

	return txHash, nil
}

// BuildSignedTx constructs and signs an EIP-1559 (type 2) transaction,
// returning the raw bytes ready for eth_sendRawTransaction. It does not reserve
// a nonce; callers that intend to broadcast should use SendTransactionWithParams.
func (w *Wallet) BuildSignedTx(to string, value *big.Int, data []byte, params TxParams) ([]byte, error) {
	// Resolve defaults.
	var nonce uint64
	if params.Nonce != nil {
		nonce = *params.Nonce
	} else {
		var err error
		nonce, err = w.GetTransactionCount()
		if err != nil {
			return nil, fmt.Errorf("wallet: fetching nonce: %w", err)
		}
	}

	maxPriorityFee := params.MaxPriorityFeePerGas
	if maxPriorityFee == nil {
		maxPriorityFee = big.NewInt(1_000_000_000) // 1 gwei
	}

	maxFee := params.MaxFeePerGas
	if maxFee == nil {
		maxFee = big.NewInt(30_000_000_000) // 30 gwei
	}

	gasLimit := params.GasLimit
	if gasLimit == 0 {
		if len(data) == 0 {
			gasLimit = 21000 // plain ETH transfer
		} else {
			gasLimit = 100000 // contract call
		}
	}

	chainID := big.NewInt(w.cfg.ChainID)

	// Parse destination address.
	toBytes, err := hexToBytes(to)
	if err != nil {
		return nil, fmt.Errorf("wallet: invalid to address: %w", err)
	}
	// An empty `to` RLP-encodes as contract creation, so anything other than a 20-byte address is
	// rejected, as Rust does when it parses `to` as an alloy Address.
	if len(toBytes) != addressLen {
		return nil, fmt.Errorf("wallet: invalid to address: must be %d bytes (got %d)", addressLen, len(toBytes))
	}

	if value == nil {
		value = new(big.Int)
	}

	// Build unsigned tx fields for signing:
	// [chainId, nonce, maxPriorityFeePerGas, maxFeePerGas, gasLimit, to, value, data, accessList]
	unsignedFields := []any{
		chainID,
		nonce,
		maxPriorityFee,
		maxFee,
		gasLimit,
		toBytes,
		value,
		data,
		[]any{}, // empty access list
	}

	// RLP encode and prepend type byte for signing hash.
	rlpUnsigned := rlpEncodeList(unsignedFields)
	sigPayload := append([]byte{0x02}, rlpUnsigned...)

	// Keccak256 hash.
	h := sha3.NewLegacyKeccak256()
	h.Write(sigPayload)
	txHash := h.Sum(nil)

	// Sign the hash.
	sig, err := signDigest(w.privateKey, txHash)
	if err != nil {
		return nil, fmt.Errorf("wallet: signing failed: %w", err)
	}

	// sig is 65 bytes: r(32) || s(32) || v(1) where v = 27 or 28.
	// EIP-1559 uses raw recovery ID: 0 or 1.
	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:64])
	v := uint64(sig[64] - 27) // convert from Ethereum v (27/28) to raw (0/1)

	// Build signed tx fields:
	// [chainId, nonce, maxPriorityFeePerGas, maxFeePerGas, gasLimit, to, value, data, accessList, v, r, s]
	signedFields := []any{
		chainID,
		nonce,
		maxPriorityFee,
		maxFee,
		gasLimit,
		toBytes,
		value,
		data,
		[]any{}, // empty access list
		v,
		r,
		s,
	}

	rlpSigned := rlpEncodeList(signedFields)
	return append([]byte{0x02}, rlpSigned...), nil
}

// hexToBytes converts a hex string (with optional 0x prefix) to bytes.
func hexToBytes(s string) ([]byte, error) {
	s = strings.TrimPrefix(s, "0x")
	return hex.DecodeString(s)
}

// SendRawTransaction broadcasts a signed transaction.
func (w *Wallet) SendRawTransaction(signedTxHex string) (string, error) {
	return w.SendRawTransactionWithContext(context.Background(), signedTxHex)
}

// SendRawTransactionWithContext broadcasts a signed transaction.
func (w *Wallet) SendRawTransactionWithContext(ctx context.Context, signedTxHex string) (string, error) {
	result, err := w.rpcCallContext(ctx, "eth_sendRawTransaction", []any{signedTxHex})
	if err != nil {
		return "", err
	}
	txHash, ok := result.(string)
	if !ok {
		return "", fmt.Errorf("wallet: unexpected tx hash type")
	}
	return txHash, nil
}
