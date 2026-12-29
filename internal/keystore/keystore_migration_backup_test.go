// Code organization: part of package keystore, split by responsibility to honor the ~500-line cap.
package keystore

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The migration rewrites the only copy of every secret the agent holds, unattended, at the first
// boot after an upgrade. It must leave the original bytes on disk BEFORE it rewrites anything, so
// that no combination of failures loses them. The v1.7.0 premortem (FUTURE ME, finding 1) found the
// original only in a local variable: if both the verify and the restore write failed, the secrets
// were gone, and the log line pointed to a copy that did not exist.
func TestMachineKeystoreMigration_BacksUpTheOriginalBeforeRewriting(t *testing.T) {
	dir := t.TempDir()
	const id = "aaaabbbbccccdddd"
	path := writeLegacyKeystore(t, dir, id, map[string]string{"deepseek_api_key": "sk-backup"})
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	ks, report, err := openMachineKeystoreReport(path, machineKeyPrefix+id, false)
	if err != nil || ks == nil {
		t.Fatalf("migration: %v", err)
	}
	backup, readErr := os.ReadFile(path + keystorePreRenameSuffix)
	if readErr != nil || !bytes.Equal(backup, original) {
		t.Fatalf("the pre-rename original must be kept byte for byte at %s (err %v)", path+keystorePreRenameSuffix, readErr)
	}
	// POSIX permission bits are not meaningful on Windows (ACL-based), as in TestConfigWrite_IsOwnerOnly;
	// the byte-for-byte and report checks still run there.
	if info, _ := os.Stat(path + keystorePreRenameSuffix); runtime.GOOS != "windows" && (info == nil || info.Mode().Perm() != 0o600) {
		t.Fatalf("the backup holds every secret and must be mode 0600, got %v", info)
	}
	if !report.Attempted || !report.Migrated || report.BackupPath != path+keystorePreRenameSuffix {
		t.Fatalf("the report must say the migration ran, succeeded, and where the backup is: %+v", report)
	}
}

// If the backup cannot be written, nothing is rewritten. The keystore still opens for this run with
// the pre-rename key, so the secrets stay usable, and the migration is tried again next boot.
func TestMachineKeystoreMigration_RefusesToRewriteWithoutABackup(t *testing.T) {
	dir := t.TempDir()
	const id = "1111222233334444"
	path := writeLegacyKeystore(t, dir, id, map[string]string{"openai_api_key": "sk-keep"})
	original, _ := os.ReadFile(path)
	// A directory where the backup file must go makes the backup write fail.
	if err := os.Mkdir(path+keystorePreRenameSuffix, 0o700); err != nil {
		t.Fatal(err)
	}

	ks, report, err := openMachineKeystoreReport(path, machineKeyPrefix+id, false)
	if err != nil || ks == nil {
		t.Fatalf("the keystore must still open with the pre-rename key: %v", err)
	}
	if got, _ := ks.Get("openai_api_key"); got != "sk-keep" {
		t.Fatalf("secret unreadable after a refused migration: %q", got)
	}
	if now, _ := os.ReadFile(path); !bytes.Equal(now, original) {
		t.Fatal("the keystore was rewritten although no backup could be written")
	}
	if !report.Attempted || report.Migrated || !strings.Contains(report.Detail, "backup") {
		t.Fatalf("the report must say the migration was refused for want of a backup: %+v", report)
	}
}

// A second boot must not replace the first backup: it is the true original.
func TestMachineKeystoreMigration_KeepsAnExistingBackup(t *testing.T) {
	dir := t.TempDir()
	const id = "5555666677778888"
	path := writeLegacyKeystore(t, dir, id, map[string]string{"k": "v"})
	earlier := []byte("an earlier original")
	if err := os.WriteFile(path+keystorePreRenameSuffix, earlier, 0o600); err != nil {
		t.Fatal(err)
	}
	_, report, err := openMachineKeystoreReport(path, machineKeyPrefix+id, false)
	if err != nil || !report.Migrated {
		t.Fatalf("an existing backup must not block the migration: %+v err %v", report, err)
	}
	if got, _ := os.ReadFile(path + keystorePreRenameSuffix); !bytes.Equal(got, earlier) {
		t.Fatal("an existing pre-rename backup was overwritten")
	}
}

// A keystore that opens under the current key needs no migration, and the report says nothing ran.
func TestMachineKeystoreMigration_ReportsNothingWhenNoMigrationRuns(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keystore.enc")
	ks, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: machineKeyPrefix + "x"})
	if err != nil {
		t.Fatal(err)
	}
	_ = ks.Set("k", "v")
	_ = ks.Save()
	_, report, err := openMachineKeystoreReport(path, machineKeyPrefix+"x", false)
	if err != nil || report.Attempted {
		t.Fatalf("a current keystore must open with no migration attempted: %+v err %v", report, err)
	}
}
