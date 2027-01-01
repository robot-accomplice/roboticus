package mechanic

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// writeAged writes a file with the given content and mtime so retention-by-mtime
// is deterministic in tests (never relies on write order).
func writeAged(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func names(entries []reclaimEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = filepath.Base(e.Path)
	}
	sort.Strings(out)
	return out
}

// TestGatherDBSnapshots_MatchesEverySnapshotInBackupDir: the DB backup dir is the
// mechanic-owned auto-snapshot area, so the gatherer must sweep EVERY *.db
// snapshot there — the canonical `state.db.backup.<stamp>.db`, an off-signature
// manual/preclean `state.db.manual-health.<stamp>.db`, AND a `.db.failed`
// verification reject — so retention can bound the whole 9GB pile, not just the
// canonically-named subset. It must NOT match non-snapshot files.
func TestGatherDBSnapshots_MatchesEverySnapshotInBackupDir(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 7, 9, 0, 0, 0, 0, time.UTC)
	writeAged(t, filepath.Join(dir, "state.db.backup.20260707-063228.db"), "x", base)
	writeAged(t, filepath.Join(dir, "state.db.manual-health.20260507-214815.db"), "x", base) // off-signature snapshot
	writeAged(t, filepath.Join(dir, "state.db.backup.20260708-124905.db.failed"), "x", base) // verification reject
	writeAged(t, filepath.Join(dir, "README.txt"), "x", base)                                // not a snapshot
	writeAged(t, filepath.Join(dir, "notes.json"), "x", base)                                // not a snapshot

	got, err := gatherDBSnapshots(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"state.db.backup.20260707-063228.db",
		"state.db.backup.20260708-124905.db.failed",
		"state.db.manual-health.20260507-214815.db",
	}
	if g := names(got); !equalStrs(g, want) {
		t.Fatalf("gatherDBSnapshots = %v; want %v", g, want)
	}
}

// TestGatherCorruptForensics_GroupsByStampKeepingCompleteSets: corruption
// forensics are written as a db+wal+shm SET per event; the gatherer groups by
// event stamp so retention keeps/deletes COMPLETE sets, never a half set. Files
// that aren't corrupt-forensics (the live db, a normal backup) are ignored.
func TestGatherCorruptForensics_GroupsByStampKeepingCompleteSets(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	writeAged(t, dbPath, "live", time.Now()) // live DB — never a candidate
	old := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	next := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	// Two events, each a complete set.
	writeAged(t, dbPath+".corrupt.20260601-101010.bak", "x", old)
	writeAged(t, dbPath+"-wal.corrupt.20260601-101010.bak", "x", old)
	writeAged(t, dbPath+"-shm.corrupt.20260601-101010.bak", "x", old)
	writeAged(t, dbPath+".corrupt.20260701-101010.bak", "x", next)
	writeAged(t, dbPath+"-wal.corrupt.20260701-101010.bak", "x", next)

	groups, err := gatherCorruptForensics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Fatalf("want 2 forensic event groups; got %d (%v)", len(groups), groups)
	}
	// keep newest 1 event -> the older 3-file set is removed as a whole.
	remove := planRetentionGroups(groups, 1)
	if len(remove) != 3 {
		t.Fatalf("keep=1 event should remove the older complete 3-file set; got %d", len(remove))
	}
	for _, e := range remove {
		if !containsStamp(e.Path, "20260601-101010") {
			t.Fatalf("removed a file from the KEPT newest set: %s", e.Path)
		}
	}
}

// TestGatherConfigSiblings_SweepsUnprunedSiblingsExcludingLiveFile: sibling config
// backups written next to the live file (never pruned — roboticus.toml.duncan.bak,
// FIRMWARE.toml.bak.<stamp>, .narrator-backup) are all candidates; the LIVE config
// file itself and unrelated files are never candidates.
func TestGatherConfigSiblings_SweepsUnprunedSiblingsExcludingLiveFile(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "roboticus.toml")
	now := time.Now()
	writeAged(t, cfg, "live", now)
	writeAged(t, filepath.Join(dir, "roboticus.toml.bak"), "x", now)
	writeAged(t, filepath.Join(dir, "roboticus.toml.duncan.bak"), "x", now)
	writeAged(t, filepath.Join(dir, "roboticus.toml.backup.20260627-130459"), "x", now)
	writeAged(t, filepath.Join(dir, "roboticus.db"), "x", now)  // different base — ignore
	writeAged(t, filepath.Join(dir, "roboticus.pid"), "x", now) // different base — ignore

	got, err := gatherConfigSiblings(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"roboticus.toml.backup.20260627-130459",
		"roboticus.toml.bak",
		"roboticus.toml.duncan.bak",
	}
	if g := names(got); !equalStrs(g, want) {
		t.Fatalf("gatherConfigSiblings = %v; want %v (never the live file)", g, want)
	}
}

// TestGatherRecoveryDirs_ReturnsImmediateSubdirsOnly: recovery/ snapshots are
// per-event SUBDIRECTORIES; the gatherer returns each as a directory reclaim
// entry (RemoveAll on apply), not the files inside them.
func TestGatherRecoveryDirs_ReturnsImmediateSubdirsOnly(t *testing.T) {
	dir := t.TempDir()
	writeAged(t, filepath.Join(dir, "20260501-181107", "recovered.sql"), "x", time.Now())
	writeAged(t, filepath.Join(dir, "pre-restore-20260507-102232", "state.db"), "x", time.Now())
	writeAged(t, filepath.Join(dir, "stray.txt"), "x", time.Now()) // loose file — not a snapshot dir

	got, err := gatherRecoveryDirs(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"20260501-181107", "pre-restore-20260507-102232"}
	if g := names(got); !equalStrs(g, want) {
		t.Fatalf("gatherRecoveryDirs = %v; want %v", g, want)
	}
	for _, e := range got {
		if !e.IsDir {
			t.Fatalf("recovery entries must be marked IsDir for RemoveAll: %s", e.Path)
		}
	}
}

// TestGatherBackupsAdHoc_ExcludesDatabaseDirAndCanonicalConfigBackups: the ad-hoc
// sweep of backups/ must leave the two areas with their OWN retention alone — the
// database/ snapshot dir and canonical `<cfg>.bak.<stamp>` files — and only claim
// the unowned migration dirs + loose off-signature files.
func TestGatherBackupsAdHoc_ExcludesDatabaseDirAndCanonicalConfigBackups(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	// Owned-elsewhere: must be excluded.
	writeAged(t, filepath.Join(dir, "database", "state.db.backup.20260709-130118.db"), "x", now)
	writeAged(t, filepath.Join(dir, "roboticus.toml.bak.20260709-113844"), "x", now) // canonical config backup
	// Ad-hoc: must be claimed.
	writeAged(t, filepath.Join(dir, "pre-v0.11.3-20260331T184810", "state.db"), "x", now)
	writeAged(t, filepath.Join(dir, "roboticus.toml.pre-trim-20260701-192719"), "x", now)

	got, err := gatherBackupsAdHoc(dir, []string{"roboticus.toml"})
	if err != nil {
		t.Fatal(err)
	}
	// Order follows the gatherer's own sort. The product rename moved this entry: "roboticus.toml..."
	// sorted AFTER "pre-v0.11.3...", "roboticus.toml..." sorts before it. The expectation encodes the
	// sort, so it moves with the name rather than the sort being loosened to hide the coupling.
	want := []string{"roboticus.toml.pre-trim-20260701-192719", "pre-v0.11.3-20260331T184810"}
	if g := names(got); !equalStrs(g, want) {
		t.Fatalf("gatherBackupsAdHoc = %v; want %v", g, want)
	}
}

func equalStrs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsStamp(path, stamp string) bool {
	return filepath.Base(path) != "" && (len(path) >= len(stamp)) && (indexOf(path, stamp) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
