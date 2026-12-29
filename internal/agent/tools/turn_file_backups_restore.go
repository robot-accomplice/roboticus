// Code organization: part of package tools, split from turn_file_backups.go (~500-line cap):
// listing, restoring, and pruning per-turn file backup manifests.
package tools

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ListSessionTurnBackups returns all persisted request manifests for sessionID
// under root, ordered newest-first (#359).
func ListSessionTurnBackups(root, sessionID string) ([]TurnBackupManifest, error) {
	if strings.TrimSpace(root) == "" {
		root = DefaultTurnBackupRoot()
	}
	sessDir := filepath.Join(root, sanitizeBackupSegment(sessionID))
	dirEntries, err := os.ReadDir(sessDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []TurnBackupManifest
	for _, de := range dirEntries {
		if !de.IsDir() {
			continue
		}
		dirPath := filepath.Join(sessDir, de.Name())
		raw, err := os.ReadFile(filepath.Join(dirPath, turnBackupManifestFile))
		if err != nil {
			continue
		}
		var m TurnBackupManifest
		if json.Unmarshal(raw, &m) == nil && len(m.Entries) > 0 {
			m.manifestDir = dirPath
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return createdAtAfter(out[i].CreatedAt, out[j].CreatedAt)
	})
	return out, nil
}

// RestoreTurnBackupWithOptions restores a request's file backups with conflict
// detection, pre-undo safety copies, and persisted undone state (#364).
func RestoreTurnBackupWithOptions(root, sessionID, requestID string, fs FileSystem, opts RestoreTurnBackupOptions) (TurnBackupManifest, error) {
	if strings.TrimSpace(root) == "" {
		root = DefaultTurnBackupRoot()
	}
	if fs == nil {
		fs = OSFileSystem{}
	}
	manifests, err := ListSessionTurnBackups(root, sessionID)
	if err != nil {
		return TurnBackupManifest{}, err
	}
	if len(manifests) == 0 {
		return TurnBackupManifest{}, fmt.Errorf("no file backups found for session %q", sessionID)
	}
	reqID := strings.TrimSpace(requestID)
	var target *TurnBackupManifest
	if reqID == "" || strings.EqualFold(reqID, "last") || strings.EqualFold(reqID, "latest") {
		for i := range manifests {
			if manifests[i].UndoneAt == "" {
				target = &manifests[i]
				break
			}
		}
		if target == nil {
			return TurnBackupManifest{}, fmt.Errorf("no remaining backups to undo for session %q (all %d recorded request(s) have already been undone)", sessionID, len(manifests))
		}
	} else {
		for i := range manifests {
			if manifests[i].RequestID == reqID {
				target = &manifests[i]
				break
			}
		}
		if target == nil {
			return TurnBackupManifest{}, fmt.Errorf("no file backup found for request %q", requestID)
		}
	}

	// 1. Conflict check: if any file changed after the request's last write,
	// refuse to overwrite unless Force is explicitly set.
	if !opts.Force {
		var conflicted []string
		for _, entry := range target.Entries {
			if entry.PostWriteSHA256 == "" {
				continue
			}
			curData, readErr := fs.ReadFile(entry.OriginalPath)
			if readErr != nil || sha256BytesHex(curData) != entry.PostWriteSHA256 {
				conflicted = append(conflicted, entry.OriginalPath)
			}
		}
		if len(conflicted) > 0 {
			return TurnBackupManifest{}, &TurnBackupConflictError{
				RequestID: target.RequestID,
				Paths:     conflicted,
			}
		}
	}

	// 2. Save a pre-undo safety copy of every file currently on disk before
	// restoring or removing it, so the undo itself is always reversible.
	preUndoDir, err := savePreUndoCopies(target.manifestDir, fs, target.Entries)
	if err != nil {
		return TurnBackupManifest{}, fmt.Errorf("save pre-undo safety copy: %w", err)
	}

	// 3. Restore all entries in reverse order.
	for i := len(target.Entries) - 1; i >= 0; i-- {
		if err := restoreBackupEntry(fs, target.Entries[i]); err != nil {
			return TurnBackupManifest{}, err
		}
	}

	// 4. Mark the manifest undone so a subsequent /undo steps to the prior request.
	target.UndoneAt = time.Now().UTC().Format(time.RFC3339Nano)
	target.PreUndoBackupDir = preUndoDir
	if target.manifestDir != "" {
		if err := persistTurnBackupManifest(target.manifestDir, *target); err != nil {
			return TurnBackupManifest{}, fmt.Errorf("mark backup manifest undone: %w", err)
		}
	}
	return *target, nil
}

func savePreUndoCopies(manifestDir string, fs FileSystem, entries []TurnFileBackup) (string, error) {
	if manifestDir == "" {
		return "", nil
	}
	var preUndoDir string
	for idx, entry := range entries {
		data, err := fs.ReadFile(entry.OriginalPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", fmt.Errorf("read current %q: %w", entry.OriginalPath, err)
		}
		if preUndoDir == "" {
			var rnd [4]byte
			_, _ = rand.Read(rnd[:])
			preUndoDir = filepath.Join(manifestDir, fmt.Sprintf("pre-undo-%d-%s", time.Now().UTC().UnixNano(), hex.EncodeToString(rnd[:])))
			if err := os.MkdirAll(preUndoDir, 0o700); err != nil {
				return "", fmt.Errorf("create pre-undo dir: %w", err)
			}
		}
		copyName := fmt.Sprintf("%03d-%s.pre-undo", idx+1, sanitizeBackupSegment(filepath.Base(entry.OriginalPath)))
		if err := writeExclusiveFile(filepath.Join(preUndoDir, copyName), data); err != nil {
			return "", fmt.Errorf("write pre-undo copy %q: %w", copyName, err)
		}
	}
	return preUndoDir, nil
}

func persistTurnBackupManifest(dir string, m TurnBackupManifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(dir, turnBackupManifestFile+".tmp")
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, filepath.Join(dir, turnBackupManifestFile))
}

func pruneSessionTurnBackups(sessionDir, keepDirName string, maxKeep int) {
	if maxKeep <= 0 || sessionDir == "" {
		return
	}
	dirEntries, err := os.ReadDir(sessionDir)
	if err != nil {
		return
	}
	type dirAge struct {
		name string
		key  string
	}
	var dirs []dirAge
	for _, de := range dirEntries {
		if !de.IsDir() {
			continue
		}
		key := ""
		if raw, err := os.ReadFile(filepath.Join(sessionDir, de.Name(), turnBackupManifestFile)); err == nil {
			var m TurnBackupManifest
			if json.Unmarshal(raw, &m) == nil {
				key = m.CreatedAt
			}
		}
		if key == "" {
			if info, err := de.Info(); err == nil {
				key = info.ModTime().UTC().Format(time.RFC3339Nano)
			}
		}
		dirs = append(dirs, dirAge{name: de.Name(), key: key})
	}
	if len(dirs) <= maxKeep {
		return
	}
	sort.Slice(dirs, func(i, j int) bool {
		return createdAtAfter(dirs[i].key, dirs[j].key)
	})
	for _, old := range dirs[maxKeep:] {
		if old.name == keepDirName {
			continue
		}
		_ = os.RemoveAll(filepath.Join(sessionDir, old.name))
	}
}

// createdAtAfter compares two RFC3339Nano timestamps chronologically rather than
// lexicographically: RFC3339Nano strips trailing fractional zeros, so "....1Z"
// sorts greater than "....101Z" as a raw string ('Z' > '0').
func createdAtAfter(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	if errA == nil && errB == nil {
		if !ta.Equal(tb) {
			return ta.After(tb)
		}
	}
	return a > b
}
