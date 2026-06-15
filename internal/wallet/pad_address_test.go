package wallet

import (
	"strings"
	"testing"
)

// TestPadAddress_OversizedDoesNotPanic pins the v1.2.0 audit fix: an oversized
// address (>32 bytes decoded) previously caused a negative slice index panic in
// copy(padded[32-len(b):], b). It must now return safe zero padding instead.
func TestPadAddress_OversizedDoesNotPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("padAddress panicked on oversized input: %v", r)
		}
	}()
	out := padAddress("0x" + strings.Repeat("ab", 40)) // 40 bytes, > 32
	if len(out) != 32 {
		t.Fatalf("padded length = %d, want 32", len(out))
	}
}

// TestPadAddress_InvalidHexReturnsZero confirms a malformed address is surfaced
// as zero padding (defense in depth) rather than silently truncated.
func TestPadAddress_InvalidHexReturnsZero(t *testing.T) {
	out := padAddress("0xnothex")
	for _, b := range out {
		if b != 0 {
			t.Fatalf("invalid address should pad to zero, got non-zero byte")
		}
	}
}

// TestPadAddress_ValidLeftPads confirms a normal 20-byte address lands in the
// low 20 bytes of the 32-byte word.
func TestPadAddress_ValidLeftPads(t *testing.T) {
	out := padAddress("0x" + strings.Repeat("11", 20))
	if len(out) != 32 {
		t.Fatalf("len = %d, want 32", len(out))
	}
	for i := 0; i < 12; i++ {
		if out[i] != 0 {
			t.Fatal("high 12 bytes must be zero padding")
		}
	}
	if out[12] != 0x11 || out[31] != 0x11 {
		t.Fatal("address bytes not placed in the low 20 bytes")
	}
}
