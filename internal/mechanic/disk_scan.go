// disk_scan.go — pure, deterministic scan + retention primitives for the mechanic
// DISK domain (see disk_domain.go for the domain wrapper and safety model).
//
// Everything here is filesystem-reading + planning ONLY: it never deletes. The
// domain layer decides propose vs apply and performs the reversible mutation, so
// these functions stay trivially unit-testable against a temp directory.

package mechanic

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"roboticus/internal/core"
)

const (
	// backupsDirName is the instance-local directory holding config backups and
	// the database/ snapshot subdir. recoveryDirName holds per-event DB recovery
	// snapshots. Both are siblings of the live DB under the instance root.
	backupsDirName  = "backups"
	dbBackupSubdir  = "database"
	recoveryDirName = "recovery"
)

// reclaimEntry is one on-disk artifact a retention pass may reclaim: its absolute
// path, last-modified time (the retention sort key), whether it is a directory
// (RemoveAll vs Remove on apply), and its size (for the report / reclaim totals).
type reclaimEntry struct {
	Path      string
	ModTime   time.Time
	IsDir     bool
	SizeBytes int64
}

// planRetention returns the entries to REMOVE so that only the newest `keep`
// survive. It is the single safety-critical primitive every reclaim class routes
// through:
//
//   - keep >= len(entries): removes nothing (the population already fits).
//   - keep <= 0: FAIL SAFE — removes nothing. A zero/negative resolved count is a
//     caller bug (a misconfigured knob), and must never be read as "delete all".
//
// The sort is newest-first with a deterministic path tie-break so identical-mtime
// sets (a db+wal+shm forensic group) and repeated runs produce a stable plan.
func planRetention(entries []reclaimEntry, keep int) []reclaimEntry {
	if keep <= 0 || len(entries) <= keep {
		return nil
	}
	sorted := make([]reclaimEntry, len(entries))
	copy(sorted, entries)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].ModTime.Equal(sorted[j].ModTime) {
			return sorted[i].ModTime.After(sorted[j].ModTime) // newest first
		}
		return sorted[i].Path < sorted[j].Path // deterministic tie-break
	})
	return sorted[keep:]
}

// planRetentionGroups keeps the newest `keep` GROUPS intact and returns every
// entry belonging to an older group. A group's age is its newest member's mtime,
// so a forensic set (db+wal+shm written together) is retained or removed as a
// whole — retention never splits a set. Same fail-safe rule as planRetention:
// keep <= 0 removes nothing.
func planRetentionGroups(groups map[string][]reclaimEntry, keep int) []reclaimEntry {
	if keep <= 0 || len(groups) <= keep {
		return nil
	}
	type g struct {
		key     string
		newest  time.Time
		entries []reclaimEntry
	}
	ordered := make([]g, 0, len(groups))
	for key, entries := range groups {
		var newest time.Time
		for _, e := range entries {
			if e.ModTime.After(newest) {
				newest = e.ModTime
			}
		}
		ordered = append(ordered, g{key: key, newest: newest, entries: entries})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].newest.Equal(ordered[j].newest) {
			return ordered[i].newest.After(ordered[j].newest)
		}
		return ordered[i].key > ordered[j].key // deterministic
	})
	var remove []reclaimEntry
	for _, grp := range ordered[keep:] {
		remove = append(remove, grp.entries...)
	}
	return remove
}

// canonicalConfigBackupRE matches the `<base>.bak.<YYYYMMDD-HHMMSS>` timestamp
// suffix that core.BackupConfigFile writes into a managed backups/ directory.
// Those files have their OWN count/age retention (core.PruneOldBackups), so the
// ad-hoc sweep must leave them alone.
var canonicalConfigBackupRE = regexp.MustCompile(`\.bak\.\d{8}-\d{6}$`)

// corruptForensicRE captures the event stamp of a `.corrupt.<stamp>.bak` forensic
// copy so a db+wal+shm set written for one corruption event shares a group key.
var corruptForensicRE = regexp.MustCompile(`\.corrupt\.(\d{8}-\d{6})\.bak$`)

// gatherDBSnapshots returns every SQLite snapshot file directly in the DB backup
// directory (backups/database). That directory is the mechanic-owned auto-backup
// area, so the whole `*.db` population is swept — the canonical
// `state.db.backup.<stamp>.db`, off-signature manual/preclean snapshots, and
// `.db.failed` verification rejects alike — while non-snapshot files are ignored.
func gatherDBSnapshots(dir string) ([]reclaimEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []reclaimEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".db") && !strings.HasSuffix(name, ".db.failed") {
			continue
		}
		if re := fileEntry(filepath.Join(dir, name), e); re != nil {
			out = append(out, *re)
		}
	}
	return out, nil
}

// gatherCorruptForensics groups `<db>*.corrupt.<stamp>.bak` forensic copies (the
// db + wal + shm set written by a corruption-recovery event) by event stamp, so
// retention keeps or deletes complete sets. The live DB and its live wal/shm are
// never candidates. The keys are event stamps.
func gatherCorruptForensics(dbPath string) (map[string][]reclaimEntry, error) {
	dir := filepath.Dir(dbPath)
	base := filepath.Base(dbPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	groups := map[string][]reclaimEntry{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// Corrupt copies are `<base>.corrupt.<stamp>.bak` or
		// `<base>-wal.corrupt...`/`<base>-shm.corrupt...`.
		if !strings.HasPrefix(name, base) {
			continue
		}
		m := corruptForensicRE.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if re := fileEntry(filepath.Join(dir, name), e); re != nil {
			groups[m[1]] = append(groups[m[1]], *re)
		}
	}
	return groups, nil
}

// gatherRecoveryDirs returns each immediate subdirectory of the recovery/ area as
// a directory reclaim entry (per-event forensic snapshot; RemoveAll on apply).
// Loose files in recovery/ are ignored — only whole event dirs are managed.
func gatherRecoveryDirs(dir string) ([]reclaimEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []reclaimEntry
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if re := fileEntry(filepath.Join(dir, e.Name()), e); re != nil {
			out = append(out, *re)
		}
	}
	return out, nil
}

// gatherConfigSiblings returns unpruned backup copies written NEXT TO a live
// config file (e.g. roboticus.toml.duncan.bak, FIRMWARE.toml.bak.<stamp>). A
// sibling is any regular file in the config's directory whose name is strictly
// prefixed by "<configbase>." — never the live config file itself, never an
// unrelated file with a different base.
func gatherConfigSiblings(configPath string) ([]reclaimEntry, error) {
	dir := filepath.Dir(configPath)
	base := filepath.Base(configPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []reclaimEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == base || !strings.HasPrefix(name, base+".") {
			continue
		}
		if re := fileEntry(filepath.Join(dir, name), e); re != nil {
			out = append(out, *re)
		}
	}
	return out, nil
}

// gatherBackupsAdHoc returns the unowned entries directly under a backups/
// directory: the ad-hoc migration snapshot dirs and loose off-signature files.
// It excludes the database/ snapshot subdir (its own retention) and canonical
// `<configbase>.bak.<stamp>` files (core.PruneOldBackups owns those).
func gatherBackupsAdHoc(backupsDir string, configBases []string) ([]reclaimEntry, error) {
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []reclaimEntry
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() && name == dbBackupSubdir {
			continue // the DB snapshot dir has its own retention
		}
		if !e.IsDir() && isCanonicalConfigBackup(name, configBases) {
			continue // canonical config backups have their own retention
		}
		if re := fileEntry(filepath.Join(backupsDir, name), e); re != nil {
			out = append(out, *re)
		}
	}
	return out, nil
}

// isCanonicalConfigBackup reports whether name is a `<configbase>.bak.<stamp>`
// managed backup for one of the known config files.
func isCanonicalConfigBackup(name string, configBases []string) bool {
	for _, base := range configBases {
		if strings.HasPrefix(name, base+".bak.") && canonicalConfigBackupRE.MatchString(name) {
			return true
		}
	}
	return false
}

// fileEntry builds a reclaimEntry from a directory entry, resolving size (walking
// a directory's contents) and mtime. Returns nil if the entry cannot be stat'd,
// so an unreadable path is skipped rather than acted on.
func fileEntry(path string, e os.DirEntry) *reclaimEntry {
	info, err := e.Info()
	if err != nil {
		return nil
	}
	size := info.Size()
	if e.IsDir() {
		size = dirSize(path)
	}
	return &reclaimEntry{Path: path, ModTime: info.ModTime(), IsDir: e.IsDir(), SizeBytes: size}
}

// dirSize sums the regular-file sizes beneath a directory for reporting reclaim
// totals. Best-effort: unreadable subpaths are skipped, never fatal.
func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, e := d.Info(); e == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// gatherStrandedCaptureDirs returns media-capture scratch directories in the
// system temp area that outlived the capture that created them.
//
// These live OUTSIDE the instance tree, which is why nothing had ever seen them:
// every other reclaim class scans a path the instance owns. camera, video and
// voice each create one per capture via core.NewCaptureTempDir and remove it on
// completion, so a directory older than minAge is one whose process died holding
// it -- a crashed ffmpeg, a killed daemon, a cancelled turn.
//
// Only immediate children of tempDir carrying core.CaptureTempPrefix are
// candidates, and only after minAge, so a capture running right now is never a
// candidate. now is injected so the age boundary is testable without sleeping.
func gatherStrandedCaptureDirs(tempDir string, minAge time.Duration, now time.Time) ([]reclaimEntry, error) {
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	cutoff := now.Add(-minAge)
	var out []reclaimEntry
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), core.CaptureTempPrefix) {
			continue
		}
		re := fileEntry(filepath.Join(tempDir, e.Name()), e)
		if re == nil || !re.ModTime.Before(cutoff) {
			continue
		}
		re.SizeBytes = dirSizeBytes(re.Path)
		out = append(out, *re)
	}
	return out, nil
}

// dirSizeBytes sums a directory tree's file sizes for the reclaim report. A walk
// error yields the bytes counted so far: a size is telemetry, and refusing to
// report a reclaim candidate because one file inside it could not be stat'd would
// hide the very artifact we are trying to surface.
func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // partial size is better than no candidate
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
