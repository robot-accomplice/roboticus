package wallet

import (
	"crypto/rand"
	"math/big"
	"testing"
)

// A private key is a scalar, and its byte width is an ENCODING detail: big.Int.Bytes()
// returns the minimal big-endian form, so about one wallet in 256 -- one whose leading
// byte is zero -- is stored in fewer than 32 bytes. A guard that keys on an exact width
// therefore locks those operators out of a correctly-written wallet, which is what
// happened when the non-key-payload guard was first added and CI's Windows leg drew such
// a key. It would have passed most runs: a 1-in-256 defect on the wallet load path,
// sitting behind a green matrix.
//
// This asserts the invariant directly: the minimal and padded encodings of the SAME
// scalar must both load and must derive the SAME address.
func TestKeyWidthIsAnEncodingDetailNotAnIdentity(t *testing.T) {
	short := 0
	for i := 0; i < 300; i++ {
		raw := make([]byte, secp256k1ScalarBytes)
		if _, err := rand.Read(raw); err != nil {
			t.Fatalf("rand: %v", err)
		}
		// Force the leading-zero case often enough to exercise it deterministically.
		if i%3 == 0 {
			raw[0] = 0
		}
		scalar := new(big.Int).SetBytes(raw)
		if scalar.Sign() == 0 {
			continue
		}
		minimal := scalar.Bytes()
		padded := scalar.FillBytes(make([]byte, secp256k1ScalarBytes))
		if len(minimal) < secp256k1ScalarBytes {
			short++
		}

		wMin, wPad := &Wallet{}, &Wallet{}
		if err := wMin.fromBytes(minimal); err != nil {
			t.Fatalf("minimal %d-byte encoding rejected: %v", len(minimal), err)
		}
		if err := wPad.fromBytes(padded); err != nil {
			t.Fatalf("padded encoding rejected: %v", err)
		}
		if wMin.address != wPad.address {
			t.Fatalf("the same scalar derived different addresses from its two encodings: %s vs %s", wMin.address, wPad.address)
		}
	}
	if short == 0 {
		t.Fatal("no short encoding was exercised; this test proves nothing without one")
	}
	t.Logf("%d/300 encodings were shorter than %d bytes; all round-tripped identically", short, secp256k1ScalarBytes)
}
