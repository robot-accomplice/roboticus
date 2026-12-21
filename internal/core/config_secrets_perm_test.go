package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestConfigWrite_IsOwnerOnly pins that a written config is not readable by other local users.
//
// WHY: the config carries inline provider api_key values. It was written 0o644, so every
// credential in it was readable by any other account on the machine -- a world-readable secrets
// file, created by the framework itself, with no indication to the operator. The daemon and CLI
// run as the config's owner, so owner-only costs nothing and closes the leak.
func TestConfigWrite_IsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningful on Windows (ACL-based); an owner-only config is a Unix multi-user-host concern")
	}
	path := filepath.Join(t.TempDir(), "kopos.toml")
	if err := os.WriteFile(path, []byte("agent.name = \"x\"\nagent.id = \"y\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := ApplyConfigPatchAtPathWithOptions(context.Background(), nil, path,
		map[string]any{"agent": map[string]any{"name": "patched"}}, ConfigPatchOptions{}); err != nil {
		t.Fatalf("patch: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		t.Fatalf("a config holding inline api_key values must not be group/world readable: mode %04o", mode)
	}
}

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
