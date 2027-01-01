// Code organization: part of package keystore, split by responsibility to honor the ~500-line cap.
package keystore

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"roboticus/internal/core"
	"os"
	"strings"
	"testing"

	"github.com/rs/zerolog/log"
)

// The keystore master key used to be derived from a machine-id file that sits in the same
// directory as the keystore (KOP-424). Anyone who could read the keystore could read the key,
// so the encryption protected nothing. The key is now 32 random bytes held in a vault the OS
// protects (the macOS login Keychain). ROBOTICUS_MASTER_KEY, when set, replaces the vault: that is
// the supported way to run a daemon with no GUI login.

// ErrMasterKeyUnavailable means the vault could not give the master key (for example, a locked
// Keychain). The keystore stays closed. There is no fallback to the machine-id key.
var ErrMasterKeyUnavailable = errors.New("keystore: master key unavailable")

// masterKeyVault stores one master key per keystore. A nil vault means the platform has none.
type masterKeyVault interface {
	// Load returns the key for account. found is false when no key is stored. An error
	// means the vault could not answer (for example, it is locked).
	Load(account string) (key string, found bool, err error)
	// Store saves the key for account.
	Store(account, key string) error
}

// processMasterKeyVault is the vault the public Open* functions use. Test binaries get nil, so
// no test writes to the developer's real Keychain; vault tests inject a fake instead.
func processMasterKeyVault() masterKeyVault {
	if testing.Testing() {
		return nil
	}
	return platformMasterKeyVault()
}

func newMasterKey() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("keystore: cannot generate master key: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// readMachinePassphrase returns the machine-id passphrase WITHOUT creating the file.
func readMachinePassphrase(machineIDFile string) (string, bool) {
	id, err := os.ReadFile(machineIDFile)
	if err != nil {
		return "", false
	}
	trimmed := strings.TrimSpace(string(id))
	if trimmed == "" {
		return "", false
	}
	return machineKeyPrefix + trimmed, true
}

func keystoreHasData(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > 0
}

// resolveMasterKey returns the key that must open this keystore: the operator's
// ROBOTICUS_MASTER_KEY, or the vault's key, which is created for a keystore that does not exist yet
// (or that a machine-id migration will move). A keystore that already holds secrets under an
// unknown key never gets a new key.
func resolveMasterKey(path, machineIDFile string, vault masterKeyVault) (string, error) {
	if env := os.Getenv("ROBOTICUS_MASTER_KEY"); env != "" {
		return env, nil
	}
	key, found, err := vault.Load(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v; unlock the login Keychain, or set ROBOTICUS_MASTER_KEY "+
			"(for example in the LaunchAgent environment) to run without a GUI login: %w",
			ErrMasterKeyUnavailable, err, ErrMasterKeyUnavailable)
	}
	if found {
		return key, nil
	}
	_, hasMachineKey := readMachinePassphrase(machineIDFile)
	if keystoreHasData(path) && !hasMachineKey {
		return "", fmt.Errorf("%w: %s exists but no key for it is in the Keychain and there is no machine-id; "+
			"restore the Keychain item or set ROBOTICUS_MASTER_KEY", ErrMasterKeyUnavailable, path)
	}
	key, err = newMasterKey()
	if err != nil {
		return "", err
	}
	// Stored BEFORE the keystore is rewritten: a crash after this point resumes the migration.
	if err := vault.Store(path, key); err != nil {
		return "", fmt.Errorf("%w: cannot store the new key in the Keychain: %v", ErrMasterKeyUnavailable, err)
	}
	return key, nil
}

// openInstanceKeystore opens the keystore at path under the vault key (or ROBOTICUS_MASTER_KEY).
// A keystore still under the machine-id key is moved once to the new key; machineIDFile is
// deleted only after the re-encrypted file proves it opens with every secret.
func openInstanceKeystore(path, machineIDFile string, vault masterKeyVault) (*Keystore, KeystoreMigrationReport, error) {
	var report KeystoreMigrationReport
	if vault == nil && os.Getenv("ROBOTICUS_MASTER_KEY") == "" {
		// No vault on this platform: the machine-id key is the only key there is.
		return openMachineKeystoreReport(path, machinePassphraseFromFile(machineIDFile), false)
	}
	key, err := resolveMasterKey(path, machineIDFile, vault)
	if err != nil {
		return nil, report, err
	}
	ks, openErr := OpenKeystore(KeystoreConfig{Path: path, Passphrase: key})
	if openErr == nil {
		return ks, report, nil
	}
	machine, ok := readMachinePassphrase(machineIDFile)
	if !ok {
		return nil, report, openErr
	}
	// The file is still under the machine-id key (or the pre-rename one).
	old, _, oldErr := openMachineKeystoreReport(path, machine, false)
	if oldErr != nil {
		return nil, report, openErr
	}
	report.Attempted = true
	if err := rekeyAndVerify(old, path, key); err != nil {
		report.Detail = "keystore migration to the Keychain key failed (" + err.Error() +
			"); the machine-id key still opens the original file"
		return nil, report, err
	}
	if err := os.Remove(machineIDFile); err != nil {
		log.Error().Err(err).Str("path", machineIDFile).Msg(
			"keystore: migrated, but the machine-id file could not be deleted; delete it by hand")
	}
	report.Migrated = true
	report.Detail = "keystore migrated from the machine-id key to a random key; the machine-id file was deleted"
	log.Warn().Str("keystore", path).Msg("keystore: " + report.Detail)
	return old, report, nil
}

func machinePassphraseFromFile(machineIDFile string) string {
	if p, ok := readMachinePassphrase(machineIDFile); ok {
		return p
	}
	return machineKeyPrefix + createMachineID(machineIDFile)
}

// rekeyAndVerify re-encrypts ks under newKey and proves the file opens with every secret. On a
// failed proof the original bytes go back. No backup file is kept: it would be encrypted under
// the key this migration deletes, so it would be unreadable.
func rekeyAndVerify(ks *Keystore, path, newKey string) error {
	original, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	want := ks.Count()
	if err := ks.Rekey(newKey); err != nil {
		return err
	}
	verify, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: newKey})
	if err == nil && verify.Count() == want {
		return nil
	}
	if restoreErr := core.AtomicWriteFile(path, original, 0o600); restoreErr != nil {
		return fmt.Errorf("migration did not verify and the original could not be restored: %w", restoreErr)
	}
	if err != nil {
		return err
	}
	return errKeystoreMigrationLostSecrets
}
