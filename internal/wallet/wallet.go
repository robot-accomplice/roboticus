package wallet

import (
	"sync"
	"sync/atomic"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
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
	privateKey        *secp256k1.PrivateKey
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
func (w *Wallet) PrivateKey() *secp256k1.PrivateKey { return w.privateKey }
