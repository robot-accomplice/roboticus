package wallet

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	decredecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/sha3"
)

// KOP-426. A verifier (an x402 facilitator, the EIP-3009 contract, an EVM node) does not check a
// signature against our public key: it RECOVERS a public key from (r, s, v) and compares the
// derived address. A wrong v therefore recovers a different address and the payment or
// transaction is refused, even though r and s are valid. The old signer flipped s to low-s
// (EIP-2) without flipping v, so about half of all signatures recovered the wrong signer.
// Every signature must recover the wallet's own address, so the test asks for all of them.
func TestSignDigest_EverySignatureRecoversTheSigner(t *testing.T) {
	const signatures = 40
	key := sha256.Sum256([]byte("kop-426 fixed test key"))
	w := &Wallet{}
	if err := w.fromBytes(key[:]); err != nil {
		t.Fatalf("load test key: %v", err)
	}

	recovered := 0
	for i := range signatures {
		var seed [8]byte
		binary.BigEndian.PutUint64(seed[:], uint64(i))
		digest := sha256.Sum256(seed[:])

		sig, err := signDigest(w.privateKey, digest[:])
		if err != nil {
			t.Fatalf("sign %d: %v", i, err)
		}
		if v := sig[64]; v != 27 && v != 28 {
			t.Fatalf("sign %d: v=%d, want 27 or 28", i, v)
		}
		// Compact form is v || r || s with v = 27 + recid for an uncompressed key.
		compact := append([]byte{sig[64]}, sig[:64]...)
		pub, _, err := decredecdsa.RecoverCompact(compact, digest[:])
		if err != nil {
			t.Errorf("sign %d: recover failed: %v", i, err)
			continue
		}
		if got := addressOf(pub); got == w.address {
			recovered++
		} else {
			t.Errorf("sign %d: recovered %s, want signer %s", i, got, w.address)
		}
	}
	if recovered != signatures {
		t.Fatalf("%d/%d signatures recover the signer; every one must", recovered, signatures)
	}
}

// addressOf derives the Ethereum address independently of the code under test.
func addressOf(pub *secp256k1.PublicKey) string {
	h := sha3.NewLegacyKeccak256()
	h.Write(pub.SerializeUncompressed()[1:])
	return "0x" + hex.EncodeToString(h.Sum(nil)[12:])
}
