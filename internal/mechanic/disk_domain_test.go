package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// buildDiskInstance lays out a temp instance dir mirroring the real prod artifact
// signatures and returns the config + configPath the disk domain resolves from.
func buildDiskInstance(t *testing.T) (*core.Config, string) {
	t.Helper()
	inst := t.TempDir()
	dbPath := filepath.Join(inst, "state.db")
	writeAged(t, dbPath, "LIVE-DB", time.Now())         // live DB — must survive
	writeAged(t, dbPath+"-wal", "LIVE-WAL", time.Now()) // live wal — must survive

	// 5 verified DB snapshots (keep newest 3 -> remove 2 oldest).
	dbDir := filepath.Join(inst, "backups", "database")
	for i, ts := range []string{
		"20260705-000000", "20260706-000000", "20260707-000000",
		"20260708-000000", "20260709-000000",
	} {
		mt := time.Date(2026, 7, 5+i, 0, 0, 0, 0, time.UTC)
		writeAged(t, filepath.Join(dbDir, "state.db.backup."+ts+".db"), "snap", mt)
	}

	// 2 corruption forensic event sets (keep newest 1 -> remove older set).
	writeAged(t, dbPath+".corrupt.20260601-101010.bak", "c", time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	writeAged(t, dbPath+"-wal.corrupt.20260601-101010.bak", "c", time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	writeAged(t, dbPath+".corrupt.20260701-101010.bak", "c", time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC))

	// 4 recovery snapshot dirs (keep newest 3 -> remove oldest).
	for i := range 4 {
		mt := time.Date(2026, 5, 1+i, 0, 0, 0, 0, time.UTC)
		d := filepath.Join(inst, "recovery", []string{"20260501", "20260502", "20260503", "20260504"}[i])
		writeAged(t, filepath.Join(d, "recovered.sql"), "r", mt)
		_ = os.Chtimes(d, mt, mt)
	}

	// Config siblings at instance root (live roboticus.toml + backups written next to it).
	configPath := filepath.Join(inst, "roboticus.toml")
	writeAged(t, configPath, "LIVE-CONFIG", time.Now()) // live config — must survive
	for i, name := range []string{
		"roboticus.toml.bak", "roboticus.toml.duncan.bak", "roboticus.toml.narrator-backup",
		"roboticus.toml.backup.20260627-130459", "roboticus.toml.bak-vault-093053",
		"roboticus.toml.pre-email.20260611.bak", "roboticus.toml.bak.pre-fallback",
		"roboticus.toml.old-1",
	} {
		mt := time.Date(2026, 6, 1+i, 0, 0, 0, 0, time.UTC)
		writeAged(t, filepath.Join(inst, name), "cfgbak", mt)
	}

	// One orphaned GGUF + the referenced bundled embedder (which is never touched).
	emb := filepath.Join(inst, "embedder")
	writeAged(t, filepath.Join(emb, "superseded-model.Q4_K_M.gguf"), "orphan", time.Now())
	writeAged(t, filepath.Join(emb, llm.BundledNomicGGUF.File), "referenced", time.Now())

	cfg := &core.Config{}
	cfg.Database.Path = dbPath
	cfg.Mechanic.DiskDBSnapshotRetentionCount = 3
	cfg.Mechanic.DiskCorruptForensicRetentionCount = 1
	cfg.Mechanic.DiskRecoveryRetentionCount = 3
	cfg.Mechanic.DiskAdHocBackupRetentionCount = 7
	return cfg, configPath
}

// TestDiskDomain_ProposeMutatesNothing: check-mode (apply=false) must surface every
// over-retention candidate but move/delete NOTHING — the propose-only contract.
func TestDiskDomain_ProposeMutatesNothing(t *testing.T) {
	cfg, configPath := buildDiskInstance(t)
	d := newDiskDomain(cfg, configPath)
	if d.Tier() != TierProposeOnly {
		t.Fatalf("disk domain must be propose-only; got %v", d.Tier())
	}

	inst := filepath.Dir(configPath)
	before := countFiles(t, inst)
	rep, err := d.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("propose Repair error: %v", err)
	}
	if len(rep.Applied) != 0 {
		t.Fatalf("propose must apply nothing; got %d applied", len(rep.Applied))
	}
	if len(rep.Proposed) == 0 {
		t.Fatal("propose should surface over-retention candidates")
	}
	if after := countFiles(t, inst); after != before {
		t.Fatalf("propose mutated the filesystem: %d -> %d files", before, after)
	}
	// Telemetry must reflect real work: the reported candidate count equals the
	// number of proposals actually recorded, not a pre-sum of the removal set.
	if detail, ok := rep.Detail.(DiskReclaimResult); !ok {
		t.Fatalf("Detail is %T, want DiskReclaimResult", rep.Detail)
	} else if detail.Candidates != len(rep.Proposed) {
		t.Fatalf("reported Candidates=%d must equal proposed=%d", detail.Candidates, len(rep.Proposed))
	}
}

// TestDiskDomain_ApplyKeepsNewestAndSpparesLiveFiles: apply reclaims the older
// artifacts of every class while keeping the newest-N recovery window AND never
// touching the live DB/config. Then a second apply is a no-op (idempotent).
func TestDiskDomain_ApplyKeepsNewestAndSparesLiveFiles(t *testing.T) {
	cfg, configPath := buildDiskInstance(t)
	inst := filepath.Dir(configPath)
	d := newDiskDomain(cfg, configPath)

	rep, err := d.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("apply Repair error: %v", err)
	}
	if len(rep.Applied) == 0 {
		t.Fatal("apply should have reclaimed over-retention artifacts")
	}
	// Telemetry must reflect bytes ACTUALLY freed: the reported count equals the
	// number of entries actually reclaimed (Rule 14 — no pre-sum over-count).
	if detail, ok := rep.Detail.(DiskReclaimResult); !ok {
		t.Fatalf("Detail is %T, want DiskReclaimResult", rep.Detail)
	} else if detail.Candidates != len(rep.Applied) {
		t.Fatalf("reported Candidates=%d must equal applied=%d", detail.Candidates, len(rep.Applied))
	}

	// Live files must survive.
	for _, live := range []string{"state.db", "state.db-wal", "roboticus.toml"} {
		if _, err := os.Stat(filepath.Join(inst, live)); err != nil {
			t.Fatalf("apply DESTROYED a live file %q: %v", live, err)
		}
	}
	// DB snapshots: newest 3 retained, oldest 2 gone.
	dbDir := filepath.Join(inst, "backups", "database")
	if got := countFiles(t, dbDir); got != 3 {
		t.Fatalf("DB snapshot retention keep=3 left %d files; want 3", got)
	}
	if _, err := os.Stat(filepath.Join(dbDir, "state.db.backup.20260709-000000.db")); err != nil {
		t.Fatalf("newest DB snapshot must be retained: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dbDir, "state.db.backup.20260705-000000.db")); !os.IsNotExist(err) {
		t.Fatal("oldest DB snapshot should have been reclaimed")
	}
	// Corruption forensics: older event set gone, newest kept.
	if _, err := os.Stat(filepath.Join(inst, "state.db.corrupt.20260601-101010.bak")); !os.IsNotExist(err) {
		t.Fatal("older corruption forensic set should have been reclaimed")
	}
	if _, err := os.Stat(filepath.Join(inst, "state.db.corrupt.20260701-101010.bak")); err != nil {
		t.Fatalf("newest corruption forensic set must be retained: %v", err)
	}
	// Recovery: 3 of 4 dirs retained.
	if got := countDirs(t, filepath.Join(inst, "recovery")); got != 3 {
		t.Fatalf("recovery retention keep=3 left %d dirs; want 3", got)
	}

	// Idempotent: a second apply proposes/reclaims nothing new.
	rep2, err := d.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("second apply error: %v", err)
	}
	if len(rep2.Applied) != 0 {
		t.Fatalf("second apply must be a no-op; reclaimed %d again", len(rep2.Applied))
	}
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() {
			n++
		}
	}
	return n
}

func countDirs(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			n++
		}
	}
	return n
}
