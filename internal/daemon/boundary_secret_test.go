package daemon

import (
	"bytes"
	"testing"
)

// TestNewBoundarySecret_RandomAndStrong pins the v1.2.0 audit CRITICAL fix: the
// HMAC trust-boundary secret must be unguessable. The old derivation hashed only
// public agent identity (recomputable by an attacker); the replacement is a
// fresh 32-byte random secret per process, so two generations differ and it is
// never the empty/short key the loop used to pass.
func TestNewBoundarySecret_RandomAndStrong(t *testing.T) {
	a, err := newBoundarySecret()
	if err != nil {
		t.Fatalf("newBoundarySecret: %v", err)
	}
	if len(a) < 16 {
		t.Fatalf("boundary secret too short for HMAC security: %d bytes", len(a))
	}
	if len(a) != boundarySecretLen {
		t.Fatalf("boundary secret = %d bytes, want %d", len(a), boundarySecretLen)
	}

	b, err := newBoundarySecret()
	if err != nil {
		t.Fatalf("newBoundarySecret: %v", err)
	}
	if bytes.Equal(a, b) {
		t.Fatal("two boundary secrets are identical — not random (predictable key is forgeable)")
	}
}
