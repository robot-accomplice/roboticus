package tools

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kopos/internal/core"
)

const (
	// DefaultTurnBackupRetention caps how many per-request backup directories
	// are retained per session in the kopos data directory (#359).
	DefaultTurnBackupRetention = 50
	turnBackupManifestFile     = "manifest.json"
)

// DefaultTurnBackupRoot returns the durable kopos data directory where
// per-request pre-edit file backups are stored (#359).
func DefaultTurnBackupRoot() string {
	return filepath.Join(core.ConfigDir(), "turn-backups")
}

// TurnFileBackup records the pre-request state and post-write hash of a file
// modified during a request so every change is reported and safely reversible (#356, #359, #364).
type TurnFileBackup struct {
	OriginalPath    string `json:"original_path"`
	BackupPath      string `json:"backup_path,omitempty"`
	Existed         bool   `json:"existed"`
	PostWriteSHA256 string `json:"post_write_sha256,omitempty"`
}

// TurnBackupManifest is persisted in each request's backup directory so guard
// retries share the same pre-request snapshots and user-facing restore commands
// can list and revert changes across restarts (#359, #364).
type TurnBackupManifest struct {
	SessionID        string           `json:"session_id"`
	RequestID        string           `json:"request_id"`
	CreatedAt        string           `json:"created_at"`
	UndoneAt         string           `json:"undone_at,omitempty"`
	PreUndoBackupDir string           `json:"pre_undo_backup_dir,omitempty"`
	Entries          []TurnFileBackup `json:"entries"`
	// manifestDir is populated on load so RestoreTurnBackup can persist UndoneAt
	// back to the exact request directory. Never serialized.
	manifestDir string `json:"-"`
}

// RestoreTurnBackupOptions controls conflict handling during RestoreTurnBackupWithOptions (#364).
type RestoreTurnBackupOptions struct {
	Force bool
}

// TurnBackupConflictError is returned when one or more files changed on disk
// after the request's last recorded write and Force was not set (#364).
type TurnBackupConflictError struct {
	RequestID string
	Paths     []string
}

func (e *TurnBackupConflictError) Error() string {
	return fmt.Sprintf(
		"file(s) changed since request %s (%s); refusing to overwrite later edits. Run `/undo %s --force` (or `/undo --force`) to proceed (a safety copy of the current content will be saved first)",
		e.RequestID, strings.Join(e.Paths, ", "), e.RequestID,
	)
}

func sha256BytesHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TurnFileBackupLedger snapshots each existing file once before its first
// modification in a request, writing immutable copies (O_CREATE|O_EXCL) into a
// per-request directory under the kopos data directory (#356, #359).
type TurnFileBackupLedger struct {
	mu           sync.Mutex
	backupDir    string
	sessionDir   string
	sessionID    string
	requestID    string
	createdAt    string
	maxRetention int
	entries      map[string]TurnFileBackup
	order        []string
}

func sanitizeBackupSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "default"
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "default"
	}
	return out
}

// NewRequestBackupID returns a fresh unique request ID for standalone loops
// that do not have a pipeline-assigned turn ID.
func NewRequestBackupID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("req-%d-%s", time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]))
}

// NewTurnFileBackupLedger creates a ledger rooted directly at backupDir.
// If backupDir already holds a manifest.json from an earlier attempt of the
// same request (e.g. a guard retry), existing entries are loaded so original
// pre-request backups are never overwritten (#359).
func NewTurnFileBackupLedger(backupDir string) *TurnFileBackupLedger {
	l := &TurnFileBackupLedger{
		backupDir:    backupDir,
		sessionDir:   filepath.Dir(backupDir),
		sessionID:    filepath.Base(filepath.Dir(backupDir)),
		requestID:    filepath.Base(backupDir),
		createdAt:    time.Now().UTC().Format(time.RFC3339Nano),
		maxRetention: DefaultTurnBackupRetention,
		entries:      make(map[string]TurnFileBackup),
	}
	l.loadExistingManifest()
	return l
}

// NewTurnFileBackupLedgerForRequest opens or creates the per-request backup
// ledger under <root>/<sessionID>/<requestID>. All attempts in one request
// (including guard retries) share the same requestID and therefore the same
// pre-request backups (#359).
func NewTurnFileBackupLedgerForRequest(root, sessionID, requestID string) *TurnFileBackupLedger {
	if strings.TrimSpace(root) == "" {
		root = DefaultTurnBackupRoot()
	}
	if strings.TrimSpace(requestID) == "" {
		requestID = NewRequestBackupID()
	}
	sessDir := filepath.Join(root, sanitizeBackupSegment(sessionID))
	reqDir := filepath.Join(sessDir, sanitizeBackupSegment(requestID))
	l := &TurnFileBackupLedger{
		backupDir:    reqDir,
		sessionDir:   sessDir,
		sessionID:    sessionID,
		requestID:    requestID,
		createdAt:    time.Now().UTC().Format(time.RFC3339Nano),
		maxRetention: DefaultTurnBackupRetention,
		entries:      make(map[string]TurnFileBackup),
	}
	l.loadExistingManifest()
	return l
}

// BackupDir returns the request-scoped directory where this ledger stores files.
func (l *TurnFileBackupLedger) BackupDir() string {
	if l == nil {
		return ""
	}
	return l.backupDir
}

// RequestID returns the request/turn identifier owning this ledger.
func (l *TurnFileBackupLedger) RequestID() string {
	if l == nil {
		return ""
	}
	return l.requestID
}

func (l *TurnFileBackupLedger) loadExistingManifest() {
	raw, err := os.ReadFile(filepath.Join(l.backupDir, turnBackupManifestFile))
	if err != nil {
		return
	}
	var m TurnBackupManifest
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	if m.CreatedAt != "" {
		l.createdAt = m.CreatedAt
	}
	for _, entry := range m.Entries {
		canon := canonicalSandboxPath(filepath.Clean(entry.OriginalPath))
		if _, seen := l.entries[canon]; !seen {
			l.entries[canon] = entry
			l.order = append(l.order, canon)
		}
	}
}

func (l *TurnFileBackupLedger) writeManifestLocked() error {
	entries := make([]TurnFileBackup, 0, len(l.order))
	for _, k := range l.order {
		entries = append(entries, l.entries[k])
	}
	m := TurnBackupManifest{
		SessionID: l.sessionID,
		RequestID: l.requestID,
		CreatedAt: l.createdAt,
		Entries:   entries,
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(l.backupDir, turnBackupManifestFile+".tmp")
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, filepath.Join(l.backupDir, turnBackupManifestFile))
}

func writeExclusiveFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}

// SnapshotBeforeWrite copies an existing file's bytes into the request's backup
// directory before its first modification in the request, using O_CREATE|O_EXCL
// so an existing backup is never overwritten. Subsequent writes to the same
// canonical path in the same request (including guard retries) return the
// original pre-request backup unchanged (#359).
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
			if err := os.MkdirAll(l.backupDir, 0o700); err != nil {
				return TurnFileBackup{}, fmt.Errorf("create backup dir: %w", err)
			}
			entry := TurnFileBackup{OriginalPath: resolvedPath, Existed: false}
			l.entries[canon] = entry
			l.order = append(l.order, canon)
			_ = l.writeManifestLocked()
			pruneSessionTurnBackups(l.sessionDir, filepath.Base(l.backupDir), l.maxRetention)
			return entry, nil
		}
		return TurnFileBackup{}, fmt.Errorf("snapshot read %q: %w", resolvedPath, err)
	}

	if err := os.MkdirAll(l.backupDir, 0o700); err != nil {
		return TurnFileBackup{}, fmt.Errorf("create backup dir: %w", err)
	}
	backupName := fmt.Sprintf("%03d-%s.bak", len(l.order)+1, sanitizeBackupSegment(filepath.Base(resolvedPath)))
	backupPath := filepath.Join(l.backupDir, backupName)
	if err := writeExclusiveFile(backupPath, data); err != nil {
		return TurnFileBackup{}, fmt.Errorf("write backup %q (refusing to overwrite existing copy): %w", backupPath, err)
	}

	entry := TurnFileBackup{
		OriginalPath: resolvedPath,
		BackupPath:   backupPath,
		Existed:      true,
	}
	l.entries[canon] = entry
	l.order = append(l.order, canon)
	if err := l.writeManifestLocked(); err != nil {
		return TurnFileBackup{}, fmt.Errorf("write backup manifest: %w", err)
	}
	pruneSessionTurnBackups(l.sessionDir, filepath.Base(l.backupDir), l.maxRetention)
	return entry, nil
}

// RecordAfterWrite hashes the file on disk after a write completes and updates
// the request's manifest so /undo can detect later user edits before restoring (#364).
func (l *TurnFileBackupLedger) RecordAfterWrite(fs FileSystem, resolvedPath string) error {
	if l == nil || resolvedPath == "" {
		return nil
	}
	if fs == nil {
		fs = OSFileSystem{}
	}
	data, err := fs.ReadFile(resolvedPath)
	if err != nil {
		return fmt.Errorf("hash post-write %q: %w", resolvedPath, err)
	}
	hash := sha256BytesHex(data)
	canon := canonicalSandboxPath(filepath.Clean(resolvedPath))

	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[canon]
	if !ok {
		return nil
	}
	entry.PostWriteSHA256 = hash
	l.entries[canon] = entry
	return l.writeManifestLocked()
}

// ChangedFiles returns all files modified during this request in first-touch order.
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

// Restore reverts a single file to its pre-request state.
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

// RestoreAll reverts every file modified during this request in reverse order.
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

// RestoreTurnBackup restores all file changes recorded for requestID in
// sessionID (or the most recent non-undone request when requestID is "" or "last"),
// refusing to overwrite files modified after the request unless Force is set (#359, #364).
func RestoreTurnBackup(root, sessionID, requestID string, fs FileSystem) (TurnBackupManifest, error) {
	return RestoreTurnBackupWithOptions(root, sessionID, requestID, fs, RestoreTurnBackupOptions{})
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
