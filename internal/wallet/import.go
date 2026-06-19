package wallet

import (
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// import.go supports bring-your-own-wallet / self-custody: a user can import
// THEIR OWN private key instead of letting roboticus generate one. This is a
// trust requirement — without it, an operator might conclude roboticus custodies
// their funds. Once imported, the key is stored in the same encrypted format as
// a generated one, so the normal load/sign path (including the x402
// autonomous-payment signer) uses it transparently.

// GeneratePassphrase returns a fresh random wallet-encryption passphrase. It is
// the exported entry point for callers (e.g. the `wallet import` CLI) that must
// create a passphrase when the keystore has none yet.
func GeneratePassphrase() (string, error) {
	return generatePassphrase()
}

// PassphraseStore is the minimal keystore surface ImportSelfCustodyKey needs to
// resolve (or create) the wallet-encryption passphrase. *core.Keystore satisfies
// it; the interface keeps this package free of an import cycle on core.
type PassphraseStore interface {
	GetOrEmpty(name string) string
	Set(name, value string) error
	Save() error
}

// ImportSelfCustodyKey resolves the wallet-encryption passphrase from the keystore
// (generating and persisting a fresh one if none exists yet), then imports the
// user-supplied private key. It centralizes the self-custody import flow shared by
// the `wallet import` CLI and the dashboard wallet.key.import control so the
// passphrase handling lives in exactly one place.
func ImportSelfCustodyKey(ks PassphraseStore, cfg WalletConfig, privKeyHex string) (*Wallet, error) {
	if ks == nil {
		return nil, fmt.Errorf("wallet: keystore required to import a key")
	}
	if cfg.Passphrase == "" {
		passphrase := ks.GetOrEmpty("wallet_passphrase")
		if passphrase == "" {
			var err error
			passphrase, err = generatePassphrase()
			if err != nil {
				return nil, fmt.Errorf("wallet: generate passphrase: %w", err)
			}
			if err := ks.Set("wallet_passphrase", passphrase); err != nil {
				return nil, fmt.Errorf("wallet: store passphrase: %w", err)
			}
			if err := ks.Save(); err != nil {
				return nil, fmt.Errorf("wallet: persist keystore: %w", err)
			}
		}
		cfg.Passphrase = passphrase
	}
	return ImportPrivateKey(cfg, privKeyHex)
}

// ImportPrivateKey imports a user-supplied secp256k1 private key (hex, with or
// without 0x), derives its address, encrypts it with the configured passphrase,
// and saves it at cfg.Path. It returns the resulting wallet (with the derived
// address) so the caller can surface which address is now in use.
//
// It REFUSES to overwrite an existing key file: silently replacing a wallet
// would orphan the previous key and any funds it holds. The caller must remove
// (after backing up) an existing wallet before importing over it.
func ImportPrivateKey(cfg WalletConfig, privKeyHex string) (*Wallet, error) {
	if cfg.ChainID == 0 {
		cfg.ChainID = DefaultChainID
	}
	if cfg.Passphrase == "" {
		return nil, fmt.Errorf("wallet: passphrase required to import a key (keystore must be unlocked)")
	}

	keyBytes, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(privKeyHex), "0x"))
	if err != nil {
		return nil, fmt.Errorf("wallet: private key must be hex-encoded: %w", err)
	}
	if len(keyBytes) != 32 {
		return nil, fmt.Errorf("wallet: private key must be 32 bytes, got %d", len(keyBytes))
	}

	w := &Wallet{cfg: cfg}
	if err := w.fromBytes(keyBytes); err != nil {
		return nil, fmt.Errorf("wallet: invalid private key: %w", err)
	}

	if cfg.Path != "" {
		if _, statErr := os.Stat(cfg.Path); statErr == nil {
			return nil, fmt.Errorf("wallet: a wallet already exists at %s — back it up and remove it before importing a new key", cfg.Path)
		}
		enc, err := w.encrypt(keyBytes)
		if err != nil {
			return nil, fmt.Errorf("wallet: encrypt imported key: %w", err)
		}
		if err := os.WriteFile(cfg.Path, enc, 0o600); err != nil {
			return nil, fmt.Errorf("wallet: save imported key: %w", err)
		}
	}
	return w, nil
}
