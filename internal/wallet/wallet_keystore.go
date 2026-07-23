// Code organization: part of package wallet, split from wallet.go (~500-line cap).
package wallet

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"math/big"
	"os"

	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/hkdf"
)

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
	// fromBytes copies the scalar into a big.Int, so this buffer is dead the moment it returns.
	defer ZeroizeBytes(keyBytes)
	return w.fromBytes(keyBytes)
}

func (w *Wallet) fromBytes(keyBytes []byte) error {
	// A reload or an import replaces an existing key. Clear the outgoing one rather than dropping
	// the reference and leaving its scalar in memory -- this is the call site ZeroizePrivateKey was
	// written for, and until now it had none.
	if w.privateKey != nil {
		ZeroizePrivateKey(w.privateKey)
	}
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
	defer ZeroizeBytes(key)
	if plaintext, err := decryptAESGCM(key, nonce, ciphertext); err == nil {
		defer ZeroizeBytes(plaintext)
		return w.fromBytes(plaintext)
	}

	// Fallback: try HKDF (legacy Rust format).
	legacyKey, hkdfErr := deriveKeyHKDF(w.cfg.Passphrase, salt)
	if hkdfErr != nil {
		return hkdfErr
	}
	defer ZeroizeBytes(legacyKey)
	if plaintext, err := decryptAESGCM(legacyKey, nonce, ciphertext); err == nil {
		defer ZeroizeBytes(plaintext)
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
