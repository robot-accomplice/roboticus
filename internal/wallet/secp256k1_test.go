package wallet

import (
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
)

// The address derivation must match Ethereum's, not merely be 42 characters long: a wrong
// derivation pays into, and signs for, an address nobody controls. Private key 1 is the
// generator point, and its address is a widely published vector.
func TestPubKeyToAddress_KnownVector(t *testing.T) {
	var one secp256k1.ModNScalar
	one.SetInt(1)
	got := pubKeyToAddress(secp256k1.NewPrivateKey(&one).PubKey())
	const want = "0x7e5f4552091a69125d5dfcb7b8c2659029395bdf"
	if got != want {
		t.Fatalf("address of private key 1 = %s, want %s", got, want)
	}
}

func TestWallet_Generate_ValidAddress(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	addr := w.Address()
	if len(addr) != 42 || addr[:2] != "0x" {
		t.Errorf("invalid address: %q", addr)
	}
	if !w.PrivateKey().PubKey().IsOnCurve() {
		t.Fatal("generated key is not on secp256k1 curve")
	}
	if got := pubKeyToAddress(w.PrivateKey().PubKey()); got != addr {
		t.Fatalf("wallet address %s does not derive from its own key (%s)", addr, got)
	}
}
