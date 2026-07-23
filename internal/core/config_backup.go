package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BackupConfigFile creates a timestamped backup of a config file.
// Backups are stored in a backups/ subdirectory next to the config file.
// Old backups are pruned by count and age. Returns the backup path, or
// empty string if the source file doesn't exist.
//
// Matches Rust's backup_config_file in the Rust implementation.
// Retention for config backups. One policy for every caller that snapshots the config, so a
// wizard, a mechanic repair, and a migration import cannot drift to different answers.
const (
	ConfigBackupMaxCount   = 24
	ConfigBackupMaxAgeDays = 30
)

func BackupConfigFile(path string, maxCount int, maxAgeDays int) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("stat config: %w", err)
	}

	parent := filepath.Dir(path)
	backupDir := filepath.Join(parent, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", fmt.Errorf("create backup directory: %w", err)
	}
	// Converge an existing looser backups dir (older builds created it 0o755) to
	// owner-only: it holds config snapshots that may contain secrets.
	_ = os.Chmod(backupDir, 0o700)

	fileName := filepath.Base(path)
	stamp := time.Now().UTC().Format("20060102-150405")
	backupName := fmt.Sprintf("%s.bak.%s", fileName, stamp)
	backupPath := filepath.Join(backupDir, backupName)

	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read config: %w", err)
	}
	// Preserve the source's permission bits so a restricted config yields a
	// restricted backup, but never write a backup more permissive than owner-only
	// (0o600): the config legitimately holds secrets (server.api_key), so a
	// world-readable backup would silently defeat a config-file-permission repair.
	mode := os.FileMode(0o600)
	if p := info.Mode().Perm(); p&0o077 == 0 && p != 0 {
		mode = p
	}
	// atomicWriteFile: the backup lands beside the LIVE config, so it is subject to the same
	// truncation risk and the same test-writes-real-user-file guard.
	if err := atomicWriteFile(backupPath, data, mode); err != nil {
		return "", fmt.Errorf("write backup: %w", err)
	}
	// WriteFile applies mode only on creation and is subject to umask; force the
	// intended owner-only mode so a umask-relaxed or pre-existing file can't leak.
	if err := os.Chmod(backupPath, mode); err != nil {
		return "", fmt.Errorf("restrict backup permissions: %w", err)
	}

	// Prune old backups.
	PruneOldBackups(backupDir, fileName, maxCount, maxAgeDays)

	return backupPath, nil
}

// PruneOldBackups removes old config backups by count and age.
// Matches Rust's prune_old_backups.
func PruneOldBackups(backupDir, prefix string, maxCount, maxAgeDays int) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return
	}

	var backups []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, prefix+".bak.") {
			backups = append(backups, filepath.Join(backupDir, name))
		}
	}
	sort.Strings(backups) // Oldest first (timestamp in name sorts correctly).

	// Age-based pruning.
	if maxAgeDays > 0 {
		cutoff := time.Now().Add(-time.Duration(maxAgeDays) * 24 * time.Hour)
		var kept []string
		for _, p := range backups {
			info, err := os.Stat(p)
			if err != nil {
				continue
			}
			if info.ModTime().Before(cutoff) {
				_ = os.Remove(p)
			} else {
				kept = append(kept, p)
			}
		}
		backups = kept
	}

	// Count-based pruning: keep only the newest maxCount.
	if maxCount > 0 && len(backups) > maxCount {
		toRemove := backups[:len(backups)-maxCount]
		for _, p := range toRemove {
			_ = os.Remove(p)
		}
	}
}
