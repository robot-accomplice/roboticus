//go:build darwin

// Code organization: part of package core, split by responsibility to honor the ~500-line cap.
package core

import (
	"context"
	"encoding/hex"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	// keychainService names the Keychain item. The account is the keystore path.
	keychainService = "kopos-keystore-master-key"
	// keychainItemNotFound is the exit code of `security` when no item matches (errSecItemNotFound).
	keychainItemNotFound = 44
	// keychainTimeout bounds a call that may wait on an unlock prompt nobody can answer.
	keychainTimeout = 15 * time.Second
)

// securityBinary is the macOS Keychain CLI. A variable so a test can point at a stub.
var securityBinary = "/usr/bin/security"

// keychainVault keeps master keys in the login Keychain through /usr/bin/security (no cgo).
type keychainVault struct{}

func platformMasterKeyVault() masterKeyVault { return keychainVault{} }

func (keychainVault) run(args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), keychainTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, securityBinary, args...).Output()
	if err == nil {
		return string(out), 0, nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return "", exitErr.ExitCode(), fmt.Errorf("%s: %s", exitErr, strings.TrimSpace(string(exitErr.Stderr)))
	}
	return "", -1, err
}

// Load reads the key. Only "item not found" means no key; every other failure (a locked
// Keychain, a timeout) is an error, so the caller fails closed.
func (v keychainVault) Load(account string) (string, bool, error) {
	out, code, err := v.run("find-generic-password", "-s", keychainService, "-a", account, "-w")
	if err != nil {
		if code == keychainItemNotFound {
			return "", false, nil
		}
		return "", false, err
	}
	key := strings.TrimSpace(out)
	if raw, decErr := hex.DecodeString(key); decErr != nil || len(raw) != 32 {
		return "", false, fmt.Errorf("keychain item %q is not a 32-byte hex key", keychainService)
	}
	return key, true, nil
}

// Store writes the key. The key is on the command line for the length of one `security` call:
// the CLI offers no stdin path that works without a terminal.
func (v keychainVault) Store(account, key string) error {
	_, _, err := v.run("add-generic-password", "-U", "-s", keychainService, "-a", account, "-w", key)
	return err
}
