package keystore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMachinePassphrase_NonZeroAndPersistent guards the C2 audit fix: the machine
// ID must never be the predictable all-zero value (the old code returned zeroed
// bytes on an RNG error, deriving a guessable passphrase), it must persist, and a
// second call must return the SAME passphrase (so stored secrets stay readable
// across runs). The voice/value of this test is the security invariant, not just
// that a string comes back.
func TestMachinePassphrase_NonZeroAndPersistent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ROBOTICUS_TEST_MACHINE_ID_DIR", dir)

	first := MachinePassphrase()
	const prefix = "roboticus-machine-key:"
	if !strings.HasPrefix(first, prefix) {
		t.Fatalf("passphrase missing prefix: %q", first)
	}
	id := strings.TrimPrefix(first, prefix)
	if len(id) != 64 { // 32 random bytes hex-encoded
		t.Fatalf("machine id length = %d, want 64: %q", len(id), id)
	}
	if id == strings.Repeat("0", 64) {
		t.Fatal("machine id is the predictable all-zero value (C2 regression)")
	}

	// Persisted to disk.
	if _, err := os.Stat(filepath.Join(dir, "machine-id")); err != nil {
		t.Fatalf("machine-id not persisted: %v", err)
	}

	// Stable across calls (reads the persisted id; same passphrase => secrets stay readable).
	if second := MachinePassphrase(); second != first {
		t.Fatalf("passphrase not stable across calls: %q != %q", second, first)
	}
}
