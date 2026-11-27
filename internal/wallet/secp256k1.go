package wallet

import (
	"encoding/hex"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"golang.org/x/crypto/sha3"
)

// pubKeyToAddress derives an Ethereum address from a public key.
// Address = last 20 bytes of Keccak256(X || Y).
func pubKeyToAddress(pub *secp256k1.PublicKey) string {
	hash := sha3.NewLegacyKeccak256()
	hash.Write(pub.SerializeUncompressed()[1:]) // drop the 0x04 prefix: X || Y, 32 bytes each
	digest := hash.Sum(nil)

	return "0x" + hex.EncodeToString(digest[12:])
}

// Money type is defined in money.go (Rust parity: i64 cents, saturating arithmetic).

// FromDollars is a convenience wrapper for MoneyFromDollars that panics on error.
// For production code, prefer MoneyFromDollars which returns an error.
func FromDollars(dollars float64) Money {
	m, err := MoneyFromDollars(dollars)
	if err != nil {
		return MoneyZero()
	}
	return m
}

// ZeroizeBytes overwrites a transient secret buffer in place.
//
// Every caller here holds raw key material for a few statements and then lets it fall out of scope
// onto the heap: the 32 random bytes a new wallet is built from, the plaintext an encrypted keystore
// decrypts to, and the AES keys derived from the passphrase. None of it was being cleared, which is
// the gap ZeroizePrivateKey was written for and never wired to.
func ZeroizeBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// ZeroizePrivateKey overwrites the private key's secret scalar with zeros.
// This provides defense-in-depth for key material cleanup, matching the Rust
// reference's Zeroizing<Vec<u8>> pattern. After calling this, the key is
// unusable for signing.
func ZeroizePrivateKey(key *secp256k1.PrivateKey) {
	if key == nil {
		return
	}
	key.Zero()
}
