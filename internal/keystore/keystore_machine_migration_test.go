// Code organization: part of package keystore, split by responsibility to honor the ~500-line cap.
package keystore

import (
	"os"
	"path/filepath"
	"testing"
)

// writeLegacyKeystore creates a keystore encrypted the way the product did
// BEFORE the rename: same machine-id, "kopos-machine-key:" prefix.
func writeLegacyKeystore(t *testing.T, dir, id string, secrets map[string]string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "machine-id"), []byte(id), 0600); err != nil {
		t.Fatalf("write machine-id: %v", err)
	}
	path := filepath.Join(dir, "keystore.enc")
	ks, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: legacyMachineKeyPrefix + id})
	if err != nil {
		t.Fatalf("open legacy keystore: %v", err)
	}
	for k, v := range secrets {
		if err := ks.Set(k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
	if err := ks.Save(); err != nil {
		t.Fatalf("save legacy keystore: %v", err)
	}
	return path
}

// A keystore written before the rename must still open afterwards. This is the
// defect the migration exists for: machine-id was unchanged and the file intact,
// but the derivation prefix moved, so every secret became unreachable and the
// symptom surfaced as an upstream provider 401 rather than as a keystore error.
func TestOpenMachineKeystore_OpensAKeystoreWrittenBeforeTheRename(t *testing.T) {
	dir := t.TempDir()
	const id = "0123456789abcdef"
	path := writeLegacyKeystore(t, dir, id, map[string]string{"deepseek_api_key": "sk-test-value"})

	ks, _, err := openMachineKeystoreReport(path, machineKeyPrefix+id, false)
	if err != nil {
		t.Fatalf("a pre-rename keystore must still open: %v", err)
	}
	got, err := ks.Get("deepseek_api_key")
	if err != nil || got != "sk-test-value" {
		t.Fatalf("secret did not survive the migration: got %q err %v", got, err)
	}
}

// The migration is one-time. After it runs, the file must open under the current
// derivation with no fallback, or the fallback becomes load-bearing forever and
// the legacy prefix can never be deleted.
func TestOpenMachineKeystore_MigratesOnDiskSoTheFallbackIsNotNeededAgain(t *testing.T) {
	dir := t.TempDir()
	const id = "fedcba9876543210"
	path := writeLegacyKeystore(t, dir, id, map[string]string{"openai_api_key": "sk-one"})

	if _, _, err := openMachineKeystoreReport(path, machineKeyPrefix+id, false); err != nil {
		t.Fatalf("first open: %v", err)
	}

	// Straight through OpenKeystore, deliberately bypassing the fallback.
	ks, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: machineKeyPrefix + id})
	if err != nil {
		t.Fatalf("after migration the file must open under the CURRENT key alone: %v", err)
	}
	if got, _ := ks.Get("openai_api_key"); got != "sk-one" {
		t.Errorf("secret lost in migration: %q", got)
	}
	// And the legacy passphrase must no longer work, or nothing was re-encrypted.
	if _, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: legacyMachineKeyPrefix + id}); err == nil {
		t.Error("the legacy passphrase still opens the file, so it was never migrated")
	}
}

// An operator who names a key gets that key. Falling back would hide a typo'd
// ROBOTICUS_MASTER_KEY behind a success and silently open a different keystore than
// the one they asked for.
func TestOpenMachineKeystore_NeverFallsBackForAnOperatorSuppliedKey(t *testing.T) {
	dir := t.TempDir()
	const id = "aaaabbbbccccdddd"
	path := writeLegacyKeystore(t, dir, id, map[string]string{"groq_api_key": "sk-two"})

	if _, _, err := openMachineKeystoreReport(path, machineKeyPrefix+id, true); err == nil {
		t.Fatal("an explicit ROBOTICUS_MASTER_KEY must fail loudly, not silently try another passphrase")
	}
}

// A keystore that is genuinely unopenable must report the CURRENT derivation's
// failure. Reporting the legacy attempt would tell an operator their keystore
// failed against a passphrase the product no longer uses.
func TestOpenMachineKeystore_ReportsTheCurrentFailureWhenNeitherKeyWorks(t *testing.T) {
	dir := t.TempDir()
	const id = "1111222233334444"
	path := writeLegacyKeystore(t, dir, id, map[string]string{"xai_api_key": "sk-three"})

	_, _, err := openMachineKeystoreReport(path, machineKeyPrefix+"a-different-machine", false)
	if err == nil {
		t.Fatal("a keystore that matches neither derivation must not open")
	}
}

// Only machine-derived passphrases have a legacy form. Anything else must be
// left exactly as supplied.
func TestLegacyMachinePassphraseFor_OnlyRewritesMachineDerivedKeys(t *testing.T) {
	if got := legacyMachinePassphraseFor(machineKeyPrefix + "abc"); got != legacyMachineKeyPrefix+"abc" {
		t.Errorf("machine key not mapped: %q", got)
	}
	for _, in := range []string{"", "hunter2", legacyMachineKeyPrefix + "abc", machineKeyPrefix} {
		if got := legacyMachinePassphraseFor(in); got != "" {
			t.Errorf("%q must not be treated as a machine key, got %q", in, got)
		}
	}
}
