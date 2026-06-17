package wallet

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// TestResolveX402Nonce pins the EIP-3009 zero-nonce fix (audit HIGH): an absent
// nonce yields a fresh RANDOM 32-byte value (never zeros), a malformed one is
// REJECTED (never silently zeroed), and a valid server nonce is used verbatim.
func TestResolveX402Nonce_AbsentIsRandomNonZero(t *testing.T) {
	a, err := resolveX402Nonce("")
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 32 {
		t.Fatalf("nonce len = %d, want 32", len(a))
	}
	if bytes.Equal(a, make([]byte, 32)) {
		t.Fatal("absent nonce produced all-zeros — defeats replay protection")
	}
	b, _ := resolveX402Nonce("")
	if bytes.Equal(a, b) {
		t.Fatal("two absent-nonce resolutions are identical — not random")
	}
}

func TestResolveX402Nonce_MalformedRejected(t *testing.T) {
	for _, bad := range []string{"abcd", "0x1234", "nothex", strings.Repeat("00", 31)} {
		if _, err := resolveX402Nonce(bad); err == nil {
			t.Fatalf("malformed nonce %q must be rejected, not zeroed", bad)
		}
	}
}

func TestResolveX402Nonce_ValidServerNonceUsedVerbatim(t *testing.T) {
	want := make([]byte, 32)
	want[0], want[31] = 0xAB, 0xCD
	got, err := resolveX402Nonce("0x" + hex.EncodeToString(want))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("valid server nonce not used verbatim: got %x", got)
	}
}
