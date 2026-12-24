package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// TurnFileBackup records the pre-turn state of a file modified during a turn so
// every change is reported and reversible without relying on prose word lists (#356).
type TurnFileBackup struct {
	OriginalPath string `json:"original_path"`
	BackupPath   string `json:"backup_path,omitempty"`
	Existed      bool   `json:"existed"`
}

// TurnFileBackupLedger snapshots each existing file once before its first
// modification in a turn, keeping the exact pre-turn bytes in backupDir.
type TurnFileBackupLedger struct {
	mu        sync.Mutex
	backupDir string
	entries   map[string]TurnFileBackup
	order     []string
}

// NewTurnFileBackupLedger creates a turn-scoped backup ledger rooted at backupDir.
func NewTurnFileBackupLedger(backupDir string) *TurnFileBackupLedger {
	return &TurnFileBackupLedger{
		backupDir: backupDir,
		entries:   make(map[string]TurnFileBackup),
	}
}

// SnapshotBeforeWrite copies an existing file's bytes into backupDir before its
// first modification in the turn. Subsequent writes to the same canonical path
// in the same turn return the original pre-turn backup unchanged.
func (l *TurnFileBackupLedger) SnapshotBeforeWrite(fs FileSystem, resolvedPath string) (TurnFileBackup, error) {
	if l == nil || resolvedPath == "" {
		return TurnFileBackup{}, nil
	}
	if fs == nil {
		fs = OSFileSystem{}
	}
	canon := canonicalSandboxPath(filepath.Clean(resolvedPath))

	l.mu.Lock()
	defer l.mu.Unlock()
	if existing, ok := l.entries[canon]; ok {
		return existing, nil
	}

	data, err := fs.ReadFile(resolvedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			entry := TurnFileBackup{OriginalPath: resolvedPath, Existed: false}
			l.entries[canon] = entry
			l.order = append(l.order, canon)
			return entry, nil
		}
		return TurnFileBackup{}, fmt.Errorf("snapshot read %q: %w", resolvedPath, err)
	}

	if err := os.MkdirAll(l.backupDir, 0o700); err != nil {
		return TurnFileBackup{}, fmt.Errorf("create backup dir: %w", err)
	}
	backupName := fmt.Sprintf("%03d-%s.bak", len(l.order)+1, filepath.Base(resolvedPath))
	backupPath := filepath.Join(l.backupDir, backupName)
	if err := os.WriteFile(backupPath, data, 0o600); err != nil {
		return TurnFileBackup{}, fmt.Errorf("write backup %q: %w", backupPath, err)
	}

	entry := TurnFileBackup{
		OriginalPath: resolvedPath,
		BackupPath:   backupPath,
		Existed:      true,
	}
	l.entries[canon] = entry
	l.order = append(l.order, canon)
	return entry, nil
}

// ChangedFiles returns all files modified during this turn in first-touch order.
func (l *TurnFileBackupLedger) ChangedFiles() []TurnFileBackup {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]TurnFileBackup, 0, len(l.order))
	for _, k := range l.order {
		out = append(out, l.entries[k])
	}
	return out
}

// Restore reverts a single file to its pre-turn state (restoring original bytes
// for an existing file, or removing a file newly created in this turn).
func (l *TurnFileBackupLedger) Restore(fs FileSystem, resolvedPath string) error {
	if l == nil || resolvedPath == "" {
		return nil
	}
	if fs == nil {
		fs = OSFileSystem{}
	}
	canon := canonicalSandboxPath(filepath.Clean(resolvedPath))

	l.mu.Lock()
	entry, ok := l.entries[canon]
	l.mu.Unlock()
	if !ok {
		return fmt.Errorf("no turn backup recorded for %q", resolvedPath)
	}
	return restoreBackupEntry(fs, entry)
}

// RestoreAll reverts every file modified during this turn in reverse order.
func (l *TurnFileBackupLedger) RestoreAll(fs FileSystem) error {
	if l == nil {
		return nil
	}
	if fs == nil {
		fs = OSFileSystem{}
	}
	entries := l.ChangedFiles()
	for i := len(entries) - 1; i >= 0; i-- {
		if err := restoreBackupEntry(fs, entries[i]); err != nil {
			return err
		}
	}
	return nil
}

func restoreBackupEntry(fs FileSystem, entry TurnFileBackup) error {
	if !entry.Existed {
		if err := os.Remove(entry.OriginalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove newly created %q: %w", entry.OriginalPath, err)
		}
		return nil
	}
	data, err := os.ReadFile(entry.BackupPath)
	if err != nil {
		return fmt.Errorf("read backup %q: %w", entry.BackupPath, err)
	}
	if err := fs.WriteFile(entry.OriginalPath, data, 0o644); err != nil {
		return fmt.Errorf("restore %q: %w", entry.OriginalPath, err)
	}
	return nil
}
