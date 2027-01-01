//go:build darwin

// Code organization: part of package keystore, split by responsibility to honor the ~500-line cap.
package keystore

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

// stubSecurityWithState is a fake security that logs each command line to dir/argv, keeps what
// `security -i` reads in dir/stdin, and answers find-generic-password with the key stored there.
// dir/no-keychain makes default-keychain fail, as for a user whose HOME has no Keychain.
func stubSecurityWithState(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	stubSecurity(t, `d=`+dir+`
echo "$@" >> $d/argv
case "$1" in
default-keychain) if [ -f $d/no-keychain ]; then echo 'A default keychain could not be found.' >&2; exit 1; fi; echo '"login"' ;;
-i) cat > $d/stdin ;;
find-generic-password) [ -f $d/stdin ] || exit 44; sed -n 's/.* -w \([0-9a-f]*\)$/\1/p' $d/stdin ;;
esac`)
	return dir
}

func readStub(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// A key on the command line is readable by any local process (ps) while the call runs.
func TestKeychainVault_StoreKeepsTheKeyOffTheCommandLine(t *testing.T) {
	dir := stubSecurityWithState(t)
	key := strings.Repeat("ab", 32)
	if err := (keychainVault{}).Store("/tmp/a b/keystore.enc", key); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readStub(t, filepath.Join(dir, "argv")), key) {
		t.Fatal("the key is on a security command line")
	}
	if in := readStub(t, filepath.Join(dir, "stdin")); !strings.Contains(in, `-a "/tmp/a b/keystore.enc" -w `+key) {
		t.Fatalf("security -i got %q", in)
	}
}

// With no default Keychain, security opens a dialog that nobody may answer, and the dialog
// outlives the daemon. Store must fail at once and name the way out.
func TestKeychainVault_StoreFailsAtOnceWithNoDefaultKeychain(t *testing.T) {
	dir := stubSecurityWithState(t)
	if err := os.WriteFile(filepath.Join(dir, "no-keychain"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := (keychainVault{}).Store("a", strings.Repeat("ab", 32))
	if err == nil || !strings.Contains(err.Error(), "ROBOTICUS_MASTER_KEY") {
		t.Fatalf("err = %v, want a ROBOTICUS_MASTER_KEY hint", err)
	}
	if strings.Contains(readStub(t, filepath.Join(dir, "argv")), "-i") {
		t.Fatal("Store tried to write with no default Keychain")
	}
}

// security -i exits 0 after a failed command, and can write to another keychain than the one
// named. A key that does not read back is not stored, and a new keystore must not use it.
func TestKeychainVault_StoreFailsWhenTheKeyDoesNotReadBack(t *testing.T) {
	stubSecurity(t, `case "$1" in find-generic-password) echo `+strings.Repeat("cd", 32)+`;; esac`)
	if err := (keychainVault{}).Store("a", strings.Repeat("ab", 32)); err == nil {
		t.Fatal("a key that reads back different must be an error")
	}
}

func TestKeychainVault_StoreRejectsAnAccountThatBreaksTheCommand(t *testing.T) {
	stubSecurityWithState(t)
	if err := (keychainVault{}).Store(`/tmp/x"y`, strings.Repeat("ab", 32)); err == nil {
		t.Fatal("a quote in the account must be an error")
	}
}
