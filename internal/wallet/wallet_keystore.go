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
	// Set KOPOS_WALLET_PASSPHRASE to encrypt the wallet.
	if w.cfg.Passphrase == "" {
		return fmt.Errorf("wallet: passphrase required to load wallet (set KOPOS_WALLET_PASSPHRASE)")
	}
	return fmt.Errorf("wallet: cannot decrypt key (wrong passphrase?)")
}

func (w *Wallet) generateAndSave() error {
	if err := w.generate(); err != nil {
		return err
	}

	// Left-padded to the full scalar width: Bytes() is minimal, so a key with a zero leading
	// byte would otherwise be stored short and read back as a different-width payload.
	keyBytes := w.privateKey.D.FillBytes(make([]byte, secp256k1ScalarBytes)) //nolint:staticcheck // deprecated elliptic.Curve API; functional for secp256k1
	var data []byte

	if w.cfg.Passphrase != "" {
		var err error
		data, err = w.encrypt(keyBytes)
		if err != nil {
			return fmt.Errorf("wallet encrypt: %w", err)
		}
	} else {
		return fmt.Errorf("wallet: passphrase required to save wallet (set KOPOS_WALLET_PASSPHRASE)")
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

// fromBytes builds the wallet from a raw 32-byte secp256k1 scalar.
//
// It used to accept ANY byte slice and SetBytes it. That is what turned a writer bug
// into permanent, silent loss of funds custody: MigratePlaintextWallet encrypted the
// wallet's JSON file bytes instead of the key, the GCM tag verified on load, and ~100
// bytes of JSON became an ~800-bit scalar -- a different address, malformed signatures,
// and no error anywhere. A payload that is not a key must fail LOUDLY, because the only
// copy of the real key may already have been overwritten by the time anyone looks.
// secp256k1ScalarBytes is the exact size of a secp256k1 private key.
const secp256k1ScalarBytes = 32

func (w *Wallet) fromBytes(keyBytes []byte) error {
	// Bound by the SCALAR SIZE, not by an exact width. big.Int.Bytes() returns the minimal
	// big-endian form, so a key whose leading byte is zero is stored in fewer than 32 bytes
	// -- about one wallet in 256. Requiring exactly 32 locked those operators out of a
	// wallet that had been written correctly (caught by CI's Windows leg, which drew one).
	//
	// Longer than a scalar is still refused, which is the property this guard exists for:
	// the plaintext-migration defect encrypted a ~100-byte JSON payload, and the load path
	// turned it into a plausible wallet at the wrong address.
	if len(keyBytes) == 0 || len(keyBytes) > secp256k1ScalarBytes {
		return fmt.Errorf("wallet: private key must be 1..%d bytes, got %d (a non-key payload must never become a valid-looking wallet)", secp256k1ScalarBytes, len(keyBytes))
	}
	d := new(big.Int).SetBytes(keyBytes)
	if d.Sign() == 0 || d.Cmp(secp256k1Curve().Params().N) >= 0 {
		return fmt.Errorf("wallet: private key is not a valid secp256k1 scalar (must be in [1, N-1])")
	}
	// A reload or an import replaces an existing key. Clear the outgoing one rather than dropping
	// the reference and leaving its scalar in memory -- this is the call site ZeroizePrivateKey was
	// written for, and until now it had none.
	if w.privateKey != nil {
		ZeroizePrivateKey(w.privateKey)
	}
	// Construct ECDSA private key on secp256k1 curve.
	privKey := new(ecdsa.PrivateKey)
	privKey.D = d                                                                               //nolint:staticcheck // deprecated elliptic.Curve API; functional for secp256k1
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

// deriveKeyHKDF matches Rust's derive_key_legacy_hkdf: HKDF-SHA256 with info "kopos-wallet-encryption".
func deriveKeyHKDF(passphrase string, salt []byte) ([]byte, error) {
	h := hkdf.New(sha256.New, []byte(passphrase), salt, []byte("kopos-wallet-encryption"))
	key := make([]byte, 32)
	if _, err := io.ReadFull(h, key); err != nil {
		return nil, fmt.Errorf("wallet: HKDF key derivation failed: %w", err)
	}
	return key, nil
}
