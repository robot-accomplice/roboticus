//go:build darwin

// Code organization: part of package core, split by responsibility to honor the ~500-line cap.
package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stubSecurity(t *testing.T, script string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "security")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := securityBinary
	securityBinary = bin
	t.Cleanup(func() { securityBinary = old })
}

// Only exit 44 means "no key yet". Any other failure must not look like an empty Keychain,
// or a locked Keychain would make the daemon mint a new key over the old one.
func TestKeychainVault_OnlyItemNotFoundMeansNoKey(t *testing.T) {
	stubSecurity(t, "exit 44")
	if _, found, err := (keychainVault{}).Load("a"); err != nil || found {
		t.Fatalf("exit 44 is 'not found', not an error: found=%v err=%v", found, err)
	}
	stubSecurity(t, "echo 'User interaction is not allowed.' >&2; exit 36")
	_, found, err := (keychainVault{}).Load("a")
	if err == nil || found {
		t.Fatalf("a locked Keychain must be an error: found=%v err=%v", found, err)
	}
	if !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("error must carry the security message: %v", err)
	}
}

func TestKeychainVault_LoadRejectsAMalformedKey(t *testing.T) {
	stubSecurity(t, "echo not-hex")
	if _, _, err := (keychainVault{}).Load("a"); err == nil {
		t.Fatal("a corrupt Keychain item must be an error, not a key")
	}
}

func TestKeychainVault_LoadReturnsTheStoredKey(t *testing.T) {
	key := strings.Repeat("0f", 32)
	stubSecurity(t, "echo "+key)
	got, found, err := (keychainVault{}).Load("a")
	if err != nil || !found || got != key {
		t.Fatalf("got %q found=%v err=%v", got, found, err)
	}
}
