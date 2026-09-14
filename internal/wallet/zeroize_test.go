package wallet

import (
	"crypto/ecdsa"
	"math/big"
	"testing"
)

// A REPLACED key must be cleared, not merely dropped. ZeroizePrivateKey existed for exactly this
// and had no call site, so every wallet reload left the outgoing scalar intact in memory.
//
// MUTATION PROOF: remove the ZeroizePrivateKey call from fromBytes and this fails.
func TestWallet_ReplacingAKeyZeroizesTheOutgoingScalar(t *testing.T) {
	w := &Wallet{cfg: WalletConfig{ChainID: 1}}
	first := make([]byte, 32)
	for i := range first {
		first[i] = byte(i + 1)
	}
	if err := w.fromBytes(first); err != nil {
		t.Fatalf("first load: %v", err)
	}
	outgoing := w.privateKey
	//nolint:staticcheck // proving a scalar was CLEARED requires reading the raw scalar; that is the assertion
	if outgoing.D.Sign() == 0 {
		t.Fatal("setup: the first key must have a non-zero scalar")
	}

	second := make([]byte, 32)
	for i := range second {
		second[i] = byte(255 - i)
	}
	if err := w.fromBytes(second); err != nil {
		t.Fatalf("second load: %v", err)
	}
	//nolint:staticcheck // as above: the raw field IS the thing under test
	if outgoing.D.Sign() != 0 {
		t.Errorf("the replaced key's scalar is still in memory (D=%s); a dropped reference is not "+
			"a cleared secret", outgoing.D.String()) //nolint:staticcheck // reporting the leaked value
	}
	//nolint:staticcheck // the incoming key's scalar is likewise the thing under test
	if w.privateKey.D.Sign() == 0 {
		t.Error("the INCOMING key must be usable; zeroization must not reach past the outgoing one")
	}
}

// The transient buffers are the other half: a new wallet's 32 random bytes, and the plaintext an
// encrypted keystore decrypts to. Both were left on the heap.
func TestWallet_ZeroizeBytesClearsInPlace(t *testing.T) {
	b := []byte{1, 2, 3, 4, 5}
	ZeroizeBytes(b)
	for i, v := range b {
		if v != 0 {
			t.Fatalf("byte %d = %d, want 0: the buffer must be cleared IN PLACE, since the caller's "+
				"copy is the one that lingers", i, v)
		}
	}
	ZeroizeBytes(nil) // must not panic: callers defer this on paths that can fail early
}

// Guard the guard: a zeroizer that silently no-ops on a nil field would read as protection and
// provide none.
func TestZeroizePrivateKey_ToleratesNilWithoutPretendingToWork(t *testing.T) {
	ZeroizePrivateKey(nil)
	ZeroizePrivateKey(&ecdsa.PrivateKey{})
	k := &ecdsa.PrivateKey{D: big.NewInt(12345)} //nolint:staticcheck // constructing a raw key is the fixture
	ZeroizePrivateKey(k)
	//nolint:staticcheck // the raw scalar is the assertion
	if k.D.Sign() != 0 {
		t.Errorf("D = %s, want 0", k.D.String())
	}
}
