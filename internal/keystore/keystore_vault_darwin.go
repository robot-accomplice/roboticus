//go:build darwin

// Code organization: part of package keystore, split by responsibility to honor the ~500-line cap.
package keystore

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
	keychainService = "roboticus-keystore-master-key"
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

func (v keychainVault) run(args ...string) (string, int, error) {
	return v.runInput("", args...)
}

// runInput runs security with input on its stdin.
func (keychainVault) runInput(input string, args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), keychainTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, securityBinary, args...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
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

// Store writes the key, then reads it back. Three things shape it:
//   - The key goes on stdin to `security -i`, never on the command line, where any local process
//     can read it while the call runs.
//   - A user with no default Keychain (a daemon run with a throwaway HOME) gets an error at once.
//     Otherwise `security` opens a "Keychain Not Found" dialog that nobody may answer, and the
//     dialog outlives the daemon if the daemon stops first.
//   - `security -i` exit codes do not show a failed command, and a keychain it cannot use can
//     send the item to the default keychain. Only the read-back proves the key is stored.
func (v keychainVault) Store(account, key string) error {
	if _, _, err := v.run("default-keychain", "-d", "user"); err != nil {
		return fmt.Errorf("no default Keychain for this user (%v); set ROBOTICUS_MASTER_KEY to run without one", err)
	}
	if strings.ContainsAny(account, "\"\\\n") {
		return fmt.Errorf("keychain account %q has a quote, a backslash or a line break", account)
	}
	cmd := fmt.Sprintf("add-generic-password -U -s %s -a \"%s\" -w %s\n", keychainService, account, key)
	if _, _, err := v.runInput(cmd, "-i"); err != nil {
		return err
	}
	got, found, err := v.Load(account)
	if err != nil {
		return fmt.Errorf("read back the stored key: %w", err)
	}
	if !found || got != key {
		return fmt.Errorf("keychain item %q did not keep the key: the write failed", keychainService)
	}
	return nil
}
