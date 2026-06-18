package db

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ── GAP 1: recovery-artifact tables (.recover residue) ───────────────────────
//
// Production evidence: tables lost_and_found, lost_and_found_0, lost_and_found_1
// (~4.5 MB / ~8,400 rows) are residue from the Apr/May 2026 corruption recovery
// (`sqlite3 .recover` output for orphaned pages), never cleaned up. Their column
// signature is the EXACT `.recover` shape: rootpgno, pgno, nfield, id, c0, c1, …
// No legitimate Roboticus table carries rootpgno/pgno/nfield/c0..cN columns.
//
// The pass DETECTS by column SIGNATURE (never name, never "unregistered" —
// GAP 5 registers every sqlite_master table as system-owned before this runs),
// EXPORTS each matched table to a reversible artifact file (export-first), then
// DROPS it and removes the now-stale hippocampus entry. Real/normal tables are
// proven untouched by the signature matcher.
func TestRunHygiene_RepairRecoveryArtifactTables_ExportThenDrop(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// 1. A recovery-artifact table with the .recover column signature + rows.
	if _, err := store.ExecContext(ctx,
		`CREATE TABLE lost_and_found (
		   rootpgno INTEGER, pgno INTEGER, nfield INTEGER, id INTEGER,
		   c0 TEXT, c1 TEXT, c2 TEXT, c3 TEXT, c4 TEXT, c5 TEXT)`); err != nil {
		t.Fatalf("create lost_and_found: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO lost_and_found (rootpgno, pgno, nfield, id, c0, c1)
			 VALUES (?, ?, ?, ?, ?, ?)`, 2, 3, 6, i, "orphan", "page"); err != nil {
			t.Fatalf("seed lost_and_found row %d: %v", i, err)
		}
	}

	// 2. A normal user table with ordinary columns (must NEVER be matched).
	if _, err := store.ExecContext(ctx,
		`CREATE TABLE normal_app_table (id TEXT PRIMARY KEY, name TEXT, value TEXT)`); err != nil {
		t.Fatalf("create normal_app_table: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO normal_app_table (id, name, value) VALUES ('n1', 'alice', 'data')`); err != nil {
		t.Fatalf("seed normal_app_table: %v", err)
	}

	// 3. A real schema table (episodic_memory) with rows (must NEVER be matched).
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES ('em-1', 'episode_summary', 'a real memory', 5, 'active')`); err != nil {
		t.Fatalf("seed episodic_memory: %v", err)
	}

	// Register all tables in hippocampus first (mirrors GAP 5 running before this:
	// the artifact table IS registered, so "not registered" is not a discriminator).
	if err := NewHippocampusRegistry(store).BootstrapHippocampus(ctx); err != nil {
		t.Fatalf("bootstrap hippocampus: %v", err)
	}
	var registered int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hippocampus WHERE table_name = 'lost_and_found'`).Scan(&registered); err != nil {
		t.Fatalf("query hippocampus registration: %v", err)
	}
	if registered != 1 {
		t.Fatalf("lost_and_found hippocampus registration = %d, want 1 (GAP 5 registers it)", registered)
	}

	now := time.Date(2026, 6, 18, 12, 0, 0, 0, time.UTC)
	dropped, exported, err := store.repairRecoveryArtifactTables(ctx, false, now)
	if err != nil {
		t.Fatalf("repairRecoveryArtifactTables: %v", err)
	}
	if dropped != 1 {
		t.Fatalf("tables dropped = %d, want 1 (lost_and_found)", dropped)
	}
	if exported != 3 {
		t.Fatalf("rows exported = %d, want 3", exported)
	}

	// Artifact table dropped.
	var stillThere int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='lost_and_found'`).Scan(&stillThere); err != nil {
		t.Fatalf("query dropped table: %v", err)
	}
	if stillThere != 0 {
		t.Fatalf("lost_and_found still present = %d, want 0 (dropped)", stillThere)
	}

	// Hippocampus entry removed.
	var hippo int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hippocampus WHERE table_name = 'lost_and_found'`).Scan(&hippo); err != nil {
		t.Fatalf("query hippocampus after drop: %v", err)
	}
	if hippo != 0 {
		t.Fatalf("lost_and_found hippocampus entry = %d, want 0 (removed)", hippo)
	}

	// Export-first: artifact file exists and contains the row count + rows.
	artifactDir := filepath.Join(filepath.Dir(store.dbPath), recoveryArtifactQuarantineSubdir)
	matches, err := filepath.Glob(filepath.Join(artifactDir, "lost_and_found-*.jsonl"))
	if err != nil {
		t.Fatalf("glob artifact files: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("artifact files for lost_and_found = %d, want 1", len(matches))
	}
	header, rowLines := readRecoveryArtifact(t, matches[0])
	if header["table"] != "lost_and_found" {
		t.Fatalf("artifact table = %v, want lost_and_found", header["table"])
	}
	if int(header["row_count"].(float64)) != 3 {
		t.Fatalf("artifact row_count = %v, want 3", header["row_count"])
	}
	if header["schema"] == "" || header["schema"] == nil {
		t.Fatalf("artifact schema missing")
	}
	if len(rowLines) != 3 {
		t.Fatalf("artifact data rows = %d, want 3", len(rowLines))
	}

	// Real/normal tables UNTOUCHED.
	for _, tbl := range []string{"normal_app_table", "episodic_memory"} {
		var present int
		if err := store.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&present); err != nil {
			t.Fatalf("query %s presence: %v", tbl, err)
		}
		if present != 1 {
			t.Fatalf("%s present = %d, want 1 (untouched by signature matcher)", tbl, present)
		}
	}
	var normalRows int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM normal_app_table`).Scan(&normalRows); err != nil {
		t.Fatalf("query normal_app_table rows: %v", err)
	}
	if normalRows != 1 {
		t.Fatalf("normal_app_table rows = %d, want 1", normalRows)
	}

	// Idempotent: re-run is a no-op (table gone).
	dropped, exported, err = store.repairRecoveryArtifactTables(ctx, false, now)
	if err != nil {
		t.Fatalf("second repairRecoveryArtifactTables: %v", err)
	}
	if dropped != 0 || exported != 0 {
		t.Fatalf("second run = (%d dropped, %d exported), want idempotent (0, 0)", dropped, exported)
	}
}

// Report-only (dry-run) mode detects + reports counts but does NOT export or drop.
func TestRunHygiene_RepairRecoveryArtifactTables_ReportOnly(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`CREATE TABLE lost_and_found_0 (
		   rootpgno INTEGER, pgno INTEGER, nfield INTEGER, id INTEGER,
		   c0 TEXT, c1 TEXT, c2 TEXT, c3 TEXT)`); err != nil {
		t.Fatalf("create lost_and_found_0: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO lost_and_found_0 (rootpgno, pgno, nfield, id, c0) VALUES (2, 3, 5, 1, 'x'), (2, 4, 5, 2, 'y')`); err != nil {
		t.Fatalf("seed lost_and_found_0: %v", err)
	}

	now := time.Date(2026, 6, 18, 12, 0, 0, 0, time.UTC)
	dropped, exported, err := store.repairRecoveryArtifactTables(ctx, true, now)
	if err != nil {
		t.Fatalf("repairRecoveryArtifactTables(dryRun): %v", err)
	}
	// Report mode counts the detected table + its rows but performs no destructive op.
	if dropped != 1 {
		t.Fatalf("report dropped count = %d, want 1 (detected)", dropped)
	}
	if exported != 2 {
		t.Fatalf("report exported count = %d, want 2 (detected rows)", exported)
	}

	// Table still EXISTS.
	var present int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='lost_and_found_0'`).Scan(&present); err != nil {
		t.Fatalf("query table presence: %v", err)
	}
	if present != 1 {
		t.Fatalf("lost_and_found_0 present = %d, want 1 (report-only does not drop)", present)
	}

	// No artifact file written.
	artifactDir := filepath.Join(filepath.Dir(store.dbPath), recoveryArtifactQuarantineSubdir)
	matches, _ := filepath.Glob(filepath.Join(artifactDir, "lost_and_found_0-*.jsonl"))
	if len(matches) != 0 {
		t.Fatalf("artifact files written in report-only mode = %d, want 0", len(matches))
	}
}

// A table that shares SOME but not all signature columns (e.g. a real table that
// happens to have an "id" and even a stray "pgno"-named column) must NOT be
// matched: the predicate requires rootpgno AND pgno AND nfield AND a run of cN.
func TestRunHygiene_RepairRecoveryArtifactTables_PartialSignatureNotMatched(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Has pgno + id + a couple cN columns, but NO rootpgno/nfield → not a match.
	if _, err := store.ExecContext(ctx,
		`CREATE TABLE near_miss (id TEXT PRIMARY KEY, pgno INTEGER, c0 TEXT, c1 TEXT)`); err != nil {
		t.Fatalf("create near_miss: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO near_miss (id, pgno, c0) VALUES ('x', 1, 'data')`); err != nil {
		t.Fatalf("seed near_miss: %v", err)
	}

	now := time.Date(2026, 6, 18, 12, 0, 0, 0, time.UTC)
	dropped, exported, err := store.repairRecoveryArtifactTables(ctx, false, now)
	if err != nil {
		t.Fatalf("repairRecoveryArtifactTables: %v", err)
	}
	if dropped != 0 || exported != 0 {
		t.Fatalf("partial-signature match = (%d, %d), want (0, 0) — must not match real tables", dropped, exported)
	}
	var present int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='near_miss'`).Scan(&present); err != nil {
		t.Fatalf("query near_miss: %v", err)
	}
	if present != 1 {
		t.Fatalf("near_miss present = %d, want 1 (untouched)", present)
	}
}

// readRecoveryArtifact parses a JSON Lines artifact: first line is the header
// object, remaining lines are exported rows.
func readRecoveryArtifact(t *testing.T, path string) (map[string]any, []map[string]any) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open artifact: %v", err)
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<24)
	var header map[string]any
	var rows []map[string]any
	first := true
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("parse artifact line %q: %v", line, err)
		}
		if first {
			header = obj
			first = false
			continue
		}
		rows = append(rows, obj)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan artifact: %v", err)
	}
	return header, rows
}
