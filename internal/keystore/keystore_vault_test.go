// Code organization: part of package keystore, split by responsibility to honor the ~500-line cap.
package keystore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeVault is an in-memory masterKeyVault. lockErr simulates a locked Keychain.
type fakeVault struct {
	keys    map[string]string
	lockErr error
	loads   int
	stores  int
}

func newFakeVault() *fakeVault { return &fakeVault{keys: map[string]string{}} }

func (f *fakeVault) Load(account string) (string, bool, error) {
	f.loads++
	if f.lockErr != nil {
		return "", false, f.lockErr
	}
	k, ok := f.keys[account]
	return k, ok, nil
}

func (f *fakeVault) Store(account, key string) error {
	f.stores++
	if f.lockErr != nil {
		return f.lockErr
	}
	f.keys[account] = key
	return nil
}

// instanceWithMachineKeystore writes a keystore encrypted under the machine-id key,
// the way every install before KOP-424 stored it.
func instanceWithMachineKeystore(t *testing.T, secrets map[string]string) (path, machineIDFile string) {
	t.Helper()
	dir := t.TempDir()
	const id = "00112233445566778899aabbccddeeff"
	machineIDFile = filepath.Join(dir, "machine-id")
	if err := os.WriteFile(machineIDFile, []byte(id), 0o600); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "keystore.enc")
	ks, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: machineKeyPrefix + id})
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range secrets {
		if err := ks.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}
	return path, machineIDFile
}

// A new install must get a random key in the vault, never a machine-id.
func TestOpenInstanceKeystore_FreshInstallKeysTheKeystoreFromTheVault(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	dir := t.TempDir()
	path, idFile := filepath.Join(dir, "keystore.enc"), filepath.Join(dir, "machine-id")
	vault := newFakeVault()

	ks, _, err := openInstanceKeystore(path, idFile, vault)
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Set("k", "v"); err != nil {
		t.Fatal(err)
	}
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}

	key := vault.keys[path]
	if len(key) != 64 {
		t.Fatalf("vault key must be 32 random bytes in hex (64 chars), got %d chars", len(key))
	}
	if _, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: key}); err != nil {
		t.Fatalf("keystore must open under the vault key: %v", err)
	}
	if _, err := os.Stat(idFile); err == nil {
		t.Fatal("a fresh install must not create a machine-id: that is the weak key this change removes")
	}
}

// The migration is the whole risk: every secret the agent holds moves under a new key.
func TestOpenInstanceKeystore_MigratesFromMachineIDAndDeletesItOnlyAfterVerify(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	path, idFile := instanceWithMachineKeystore(t, map[string]string{"a": "1", "b": "2"})
	vault := newFakeVault()

	ks, report, err := openInstanceKeystore(path, idFile, vault)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Migrated {
		t.Fatalf("report must say the keystore migrated: %+v", report)
	}
	if got, _ := ks.Get("b"); got != "2" {
		t.Fatalf("secret lost in migration: %q", got)
	}
	if _, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: vault.keys[path]}); err != nil {
		t.Fatalf("migrated file must open under the vault key: %v", err)
	}
	if _, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: machineKeyPrefix + "00112233445566778899aabbccddeeff"}); err == nil {
		t.Fatal("the machine-id key must no longer open the migrated keystore")
	}
}

func TestOpenInstanceKeystore_MachineIDIsGoneAfterMigration(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	path, idFile := instanceWithMachineKeystore(t, map[string]string{"a": "1"})
	if _, _, err := openInstanceKeystore(path, idFile, newFakeVault()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(idFile); err == nil {
		t.Fatal("machine-id must be deleted after a verified migration")
	}
}

// If the rewrite fails, the old key must still open the old file.
func TestOpenInstanceKeystore_FailedMigrationKeepsMachineIDAndFile(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	path, idFile := instanceWithMachineKeystore(t, map[string]string{"a": "1"})
	before, _ := os.ReadFile(path)
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil { // the rewrite cannot create its temp file
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if _, _, err := openInstanceKeystore(path, idFile, newFakeVault()); err == nil {
		t.Skip("directory permissions did not block the write (running as root?)")
	}
	_ = os.Chmod(dir, 0o700)
	if _, err := os.Stat(idFile); err != nil {
		t.Fatal("machine-id must survive a migration that did not finish")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("keystore file must be unchanged after a failed migration")
	}
}

// A crash after the key is stored but before the rewrite must resume, not strand the keystore.
func TestOpenInstanceKeystore_ResumesAMigrationThatStoppedAfterStoringTheKey(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	path, idFile := instanceWithMachineKeystore(t, map[string]string{"a": "1"})
	vault := newFakeVault()
	vault.keys[path] = strings.Repeat("ab", 32)

	ks, _, err := openInstanceKeystore(path, idFile, vault)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := ks.Get("a"); got != "1" {
		t.Fatalf("secret lost on resume: %q", got)
	}
}

// Jon's decision: a locked Keychain fails closed. No silent machine-id fallback.
func TestOpenInstanceKeystore_LockedVaultFailsClosedWithoutFallingBackToMachineID(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	path, idFile := instanceWithMachineKeystore(t, map[string]string{"a": "1"})
	before, _ := os.ReadFile(path)
	vault := newFakeVault()
	vault.lockErr = errors.New("User interaction is not allowed")

	ks, _, err := openInstanceKeystore(path, idFile, vault)
	if err == nil || ks != nil {
		t.Fatal("a locked vault must refuse to open the keystore")
	}
	if !errors.Is(err, ErrMasterKeyUnavailable) {
		t.Fatalf("error must wrap ErrMasterKeyUnavailable: %v", err)
	}
	if !strings.Contains(err.Error(), "ROBOTICUS_MASTER_KEY") {
		t.Fatalf("error must name the headless option: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("keystore file must be untouched")
	}
	if _, statErr := os.Stat(idFile); statErr != nil {
		t.Fatal("machine-id must be untouched")
	}
}

// Headless mode: the operator supplies the key and the vault is never consulted.
func TestOpenInstanceKeystore_EnvKeyBypassesTheVault(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "operator-supplied-key")
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc")
	vault := newFakeVault()
	vault.lockErr = errors.New("locked")

	ks, _, err := openInstanceKeystore(path, filepath.Join(dir, "machine-id"), vault)
	if err != nil {
		t.Fatalf("a headless daemon with ROBOTICUS_MASTER_KEY must start with a locked vault: %v", err)
	}
	_ = ks.Set("k", "v")
	if err := ks.Save(); err != nil {
		t.Fatal(err)
	}
	if vault.loads != 0 || vault.stores != 0 {
		t.Fatalf("vault must not be touched when the env key is set: loads=%d stores=%d", vault.loads, vault.stores)
	}
	if _, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "operator-supplied-key"}); err != nil {
		t.Fatal(err)
	}
}

// A headless operator with an existing machine-id keystore moves it under their key once.
func TestOpenInstanceKeystore_EnvKeyMigratesAMachineIDKeystore(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "operator-supplied-key")
	path, idFile := instanceWithMachineKeystore(t, map[string]string{"a": "1"})

	ks, _, err := openInstanceKeystore(path, idFile, newFakeVault())
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := ks.Get("a"); got != "1" {
		t.Fatalf("secret lost: %q", got)
	}
	if _, err := os.Stat(idFile); err == nil {
		t.Fatal("machine-id must be deleted after the verified migration")
	}
}

// An existing keystore whose key is missing from the vault is not "new": do not mint a fresh key over it.
func TestOpenInstanceKeystore_ExistingKeystoreWithMissingKeyIsAnErrorNotAFreshKey(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc")
	seed, _ := OpenKeystore(KeystoreConfig{Path: path, Passphrase: "some-lost-key"})
	_ = seed.Set("a", "1")
	_ = seed.Save()
	vault := newFakeVault()

	if _, _, err := openInstanceKeystore(path, filepath.Join(dir, "machine-id"), vault); err == nil {
		t.Fatal("must refuse: the key for this keystore is not in the vault")
	}
	if len(vault.keys) != 0 {
		t.Fatal("must not store a new key for a keystore that already has secrets")
	}
}
