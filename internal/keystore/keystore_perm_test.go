package keystore

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestKeystoreSave_IsAtomicAndOwnerOnly pins the keystore write.
//
// The keystore holds EVERY secret the agent has, and Save used os.WriteFile -- which truncates
// the live file before writing. A crash, disk-full, or SIGKILL mid-write therefore left a
// truncated keystore and bricked all stored keys at once, unrecoverably: the plaintext exists
// nowhere else. It now goes through the same temp+fsync+rename helper the config writer already
// used, so a reader sees either the complete old keystore or the complete new one.
func TestKeystoreSave_IsAtomicAndOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc")

	ks, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "test-passphrase"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	if err := ks.Set("provider.api_key", "super-secret"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if err := ks.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	// Only the PERMISSION check is Unix-specific. Atomicity and the round-trip below are
	// platform-independent and must keep running on Windows: a crash mid-write bricks every secret
	// there too, so skipping the whole test would drop the coverage that actually matters most.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode&0o077 != 0 {
			t.Errorf("the keystore must be owner-only: mode %04o", mode)
		}
	}

	// A completed atomic write leaves no temp sibling behind: a lingering .tmp holding
	// ciphertext would be a second copy of every secret nobody is tracking.
	// The persisted audit log (keystore.audit.jsonl, owner-only) is an expected sibling.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "keystore.enc" {
			continue
		}
		if e.Name() == "keystore.audit.jsonl" {
			if runtime.GOOS != "windows" {
				info, err := e.Info()
				if err != nil {
					t.Fatal(err)
				}
				if mode := info.Mode().Perm(); mode&0o077 != 0 {
					t.Errorf("the keystore audit log must be owner-only: mode %04o", mode)
				}
			}
			continue
		}
		t.Errorf("atomic write must not leave residue behind: found %q", e.Name())
	}

	// The saved keystore must actually round-trip: atomicity is worthless if it writes garbage.
	reopened, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "test-passphrase"})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, err := reopened.Get("provider.api_key")
	if err != nil || got != "super-secret" {
		t.Fatalf("keystore must round-trip through the atomic write: got %q err=%v", got, err)
	}
}
