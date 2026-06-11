package wallet

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/crypto/sha3"

	"github.com/rs/zerolog/log"
)

var rpcRequestID atomic.Int64

// Wallet constants.
const (
	DefaultChainID = 8453 // Base L2
)

// WalletConfig holds wallet configuration.
type WalletConfig struct {
	Path       string `mapstructure:"path"`     // file path for encrypted key
	ChainID    int64  `mapstructure:"chain_id"` // default 8453 (Base)
	RPCURL     string `mapstructure:"rpc_url"`  // EVM JSON-RPC endpoint
	Passphrase string `mapstructure:"-"`        // from keystore only — never env vars
}

// Wallet manages an Ethereum-compatible HD wallet.
type Wallet struct {
	cfg               WalletConfig
	privateKey        *ecdsa.PrivateKey
	address           string
	txMu              sync.Mutex
	nextPendingNonce  uint64
	pendingNonceReady bool
}

// NewWallet creates or loads a wallet.
func NewWallet(cfg WalletConfig) (*Wallet, error) {
	if cfg.ChainID == 0 {
		cfg.ChainID = DefaultChainID
	}
	// Passphrase must be provided by caller (from keystore). No env var fallback.
	w := &Wallet{cfg: cfg}

	if cfg.Path != "" {
		if err := w.loadOrGenerate(); err != nil {
			return nil, err
		}
	} else {
		if err := w.generate(); err != nil {
			return nil, err
		}
	}

	return w, nil
}

// Address returns the wallet's Ethereum address.
func (w *Wallet) Address() string { return w.address }

// ChainID returns the configured chain ID.
func (w *Wallet) ChainID() int64 { return w.cfg.ChainID }

// PrivateKey returns the private key (for signing operations).
func (w *Wallet) PrivateKey() *ecdsa.PrivateKey { return w.privateKey }

func (w *Wallet) loadOrGenerate() error {
	data, err := os.ReadFile(w.cfg.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return w.generateAndSave()
		}
		return fmt.Errorf("wallet load: %w", err)
	}

	// Try decrypting.
	if w.cfg.Passphrase != "" {
		if err := w.decrypt(data); err == nil {
			log.Info().Str("address", w.address).Msg("wallet loaded (encrypted)")
			return nil
		}
	}

	// Plaintext wallet keys are rejected for security.
	// Set ROBOTICUS_WALLET_PASSPHRASE to encrypt the wallet.
	if w.cfg.Passphrase == "" {
		return fmt.Errorf("wallet: passphrase required to load wallet (set ROBOTICUS_WALLET_PASSPHRASE)")
	}
	return fmt.Errorf("wallet: cannot decrypt key (wrong passphrase?)")
}

func (w *Wallet) generateAndSave() error {
	if err := w.generate(); err != nil {
		return err
	}

	keyBytes := w.privateKey.D.Bytes() //nolint:staticcheck // deprecated elliptic.Curve API; functional for secp256k1
	var data []byte

	if w.cfg.Passphrase != "" {
		var err error
		data, err = w.encrypt(keyBytes)
		if err != nil {
			return fmt.Errorf("wallet encrypt: %w", err)
		}
	} else {
		return fmt.Errorf("wallet: passphrase required to save wallet (set ROBOTICUS_WALLET_PASSPHRASE)")
	}

	if err := os.WriteFile(w.cfg.Path, data, 0600); err != nil {
		return fmt.Errorf("wallet save: %w", err)
	}

	log.Info().Str("address", w.address).Msg("wallet generated and saved")
	return nil
}

func (w *Wallet) generate() error {
	// Generate a random 32-byte private key.
	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		return err
	}
	return w.fromBytes(keyBytes)
}

func (w *Wallet) fromBytes(keyBytes []byte) error {
	// Construct ECDSA private key on secp256k1 curve.
	privKey := new(ecdsa.PrivateKey)
	privKey.D = new(big.Int).SetBytes(keyBytes)                                                 //nolint:staticcheck // deprecated elliptic.Curve API; functional for secp256k1
	privKey.PublicKey.Curve = secp256k1Curve()                                                  //nolint:staticcheck // deprecated elliptic.Curve API; functional for secp256k1
	privKey.PublicKey.X, privKey.PublicKey.Y = privKey.PublicKey.Curve.ScalarBaseMult(keyBytes) //nolint:staticcheck // deprecated elliptic.Curve API; functional for secp256k1

	w.privateKey = privKey
	w.address = pubKeyToAddress(&privKey.PublicKey)
	return nil
}

func (w *Wallet) encrypt(plaintext []byte) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}

	key := deriveKeyArgon2id(w.cfg.Passphrase, salt)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	ciphertext := gcm.Seal(nil, nonce, plaintext, nil)

	// Format: salt(16) || nonce(12) || ciphertext (matches Rust)
	result := make([]byte, 0, len(salt)+len(nonce)+len(ciphertext))
	result = append(result, salt...)
	result = append(result, nonce...)
	result = append(result, ciphertext...)
	return result, nil
}

func (w *Wallet) decrypt(data []byte) error {
	if len(data) < 28+16 { // 16 salt + 12 nonce + 16 GCM tag minimum
		return fmt.Errorf("encrypted data too short")
	}

	salt := data[:16]
	nonce := data[16:28]
	ciphertext := data[28:]

	// Try Argon2id first (current Rust format).
	key := deriveKeyArgon2id(w.cfg.Passphrase, salt)
	if plaintext, err := decryptAESGCM(key, nonce, ciphertext); err == nil {
		return w.fromBytes(plaintext)
	}

	// Fallback: try HKDF (legacy Rust format).
	legacyKey, hkdfErr := deriveKeyHKDF(w.cfg.Passphrase, salt)
	if hkdfErr != nil {
		return hkdfErr
	}
	if plaintext, err := decryptAESGCM(legacyKey, nonce, ciphertext); err == nil {
		log.Warn().Msg("wallet decrypted with legacy HKDF; consider re-saving to upgrade to Argon2id")
		return w.fromBytes(plaintext)
	}

	return fmt.Errorf("wallet: cannot decrypt key (wrong passphrase?)")
}

func decryptAESGCM(key, nonce, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nonce, ciphertext, nil)
}

// deriveKeyArgon2id matches Rust's derive_key: Argon2id(m=65536, t=3, p=1) → 32 bytes.
func deriveKeyArgon2id(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, 3, 65536, 1, 32)
}

// deriveKeyHKDF matches Rust's derive_key_legacy_hkdf: HKDF-SHA256 with info "roboticus-wallet-encryption".
func deriveKeyHKDF(passphrase string, salt []byte) ([]byte, error) {
	h := hkdf.New(sha256.New, []byte(passphrase), salt, []byte("roboticus-wallet-encryption"))
	key := make([]byte, 32)
	if _, err := io.ReadFull(h, key); err != nil {
		return nil, fmt.Errorf("wallet: HKDF key derivation failed: %w", err)
	}
	return key, nil
}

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

	reqBody := map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcRequestID.Add(1),
		"method":  method,
		"params":  params,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("wallet: marshaling RPC request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.RPCURL, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("wallet: creating RPC request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wallet: RPC request to %s failed: %w", w.cfg.RPCURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, fmt.Errorf("wallet: reading RPC response: %w", err)
	}

	var rpcResp struct {
		Result any `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return nil, fmt.Errorf("wallet: decoding RPC response: %w", err)
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("wallet: RPC error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}

	return rpcResp.Result, nil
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
