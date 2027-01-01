package core

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestBackupConfigFile_RestrictsPermissions proves a config backup is never written
// world-readable. roboticus.toml legitimately holds plaintext secrets (server.api_key,
// the live admin-API bearer), and config-file-permission repair tightens the live file
// to 0600. A 0644 backup in a 0755 dir would silently defeat that: any local user who
// cannot read the tightened config could read the backup and recover the key. The
// backup file must be owner-only and its dir owner-only.
func TestBackupConfigFile_RestrictsPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningful on Windows (ACL-based); owner-only backup is a Unix multi-user-host concern")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(cfgPath, []byte("[server]\napi_key = \"secret\"\n"), 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	backupPath, err := BackupConfigFile(cfgPath, 5, 30)
	if err != nil {
		t.Fatalf("BackupConfigFile: %v", err)
	}
	if backupPath == "" {
		t.Fatal("expected a backup path for an existing config")
	}

	fi, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("backup perm = %#o, want owner-only (no group/other bits) — a secret-bearing config backup must not be group/world readable", perm)
	}

	di, err := os.Stat(filepath.Dir(backupPath))
	if err != nil {
		t.Fatalf("stat backup dir: %v", err)
	}
	if perm := di.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("backup dir perm = %#o, want owner-only (0700)", perm)
	}
}

// TestBackupConfigFile_PreservesStricterSourceMode proves a config already stricter
// than 0600 (e.g. read-only 0400) keeps its stricter mode in the backup rather than
// being loosened to the 0600 default.
func TestBackupConfigFile_PreservesStricterSourceMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningful on Windows (ACL-based)")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(cfgPath, []byte("x = 1\n"), 0o400); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	backupPath, err := BackupConfigFile(cfgPath, 5, 30)
	if err != nil {
		t.Fatalf("BackupConfigFile: %v", err)
	}
	fi, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o400 {
		t.Fatalf("backup perm = %#o, want 0400 (stricter source mode preserved)", perm)
	}
}
