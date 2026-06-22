package db

import (
	"context"
	"testing"
)

// A clean DB must report healthy and read the single "ok" row (not be flagged a
// transient race).
func TestDeepIntegrityRecheck_CleanIsHealthy(t *testing.T) {
	store := tempDerivedRepairStore(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO memory_fts(content, category, source_table, source_id) VALUES(?, 'episodic', 'episodic_memory', ?)`,
			"the quick brown fox jumps over the lazy dog", i); err != nil {
			t.Fatalf("seed memory_fts: %v", err)
		}
	}
	rep, err := store.DeepIntegrityRecheck(ctx)
	if err != nil {
		t.Fatalf("DeepIntegrityRecheck: %v", err)
	}
	if !rep.Healthy {
		t.Fatalf("clean DB should be healthy, got lines=%v", rep.Lines)
	}
	if rep.Transient {
		t.Fatalf("clean DB must not be flagged a transient race")
	}
	if len(rep.Lines) != 1 || rep.Lines[0] != "ok" {
		t.Fatalf("expected [ok], got %v", rep.Lines)
	}
}

// Real corruption must NOT be reported healthy. This is the regression guard for
// the false-green bug, where the recheck status was hardcoded "healthy" regardless
// of the integrity_check result.
func TestDeepIntegrityRecheck_RealCorruptionFailsLoud(t *testing.T) {
	store := tempDerivedRepairStore(t)
	ctx := context.Background()
	for i := 0; i < 8; i++ {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO memory_fts(content, category, source_table, source_id) VALUES(?, 'episodic', 'episodic_memory', ?)`,
			"lorem ipsum dolor sit amet consectetur adipiscing", i); err != nil {
			t.Fatalf("seed memory_fts: %v", err)
		}
	}
	// Inject fts5 corruption: delete a backing %_content row out from under the
	// index so the index references a now-missing document.
	if _, err := store.ExecContext(ctx,
		`DELETE FROM memory_fts_content WHERE rowid = (SELECT max(rowid) FROM memory_fts_content)`); err != nil {
		t.Skipf("could not inject fts5 corruption (%v); skipping", err)
	}
	// Only assert if the injection actually registered as an integrity failure on
	// this SQLite build (otherwise the test would prove nothing).
	var first string
	_ = store.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&first)
	if first == "ok" {
		t.Skip("fts5 corruption injection did not register as an integrity failure on this build")
	}
	rep, err := store.DeepIntegrityRecheck(ctx)
	if err != nil {
		// A hard error (e.g. VACUUM INTO refusing the corrupt DB) is itself a
		// non-healthy signal; the recheck correctly did not return a green result.
		return
	}
	if rep.Healthy {
		t.Fatalf("real corruption must not be reported healthy (lines=%v transient=%v)", rep.Lines, rep.Transient)
	}
}

// quickCheckOK underpins both the maintenance health gate and the deep recheck:
// only a single "ok" row is clean; any mismatch line (or extra rows) is not.
func TestQuickCheckOKClassification(t *testing.T) {
	cases := []struct {
		in   []string
		want bool
	}{
		{[]string{"ok"}, true},
		{[]string{"OK"}, true},
		{[]string{`fts5: checksum mismatch for table "memory_fts"`}, false},
		{[]string{"ok", "extra row"}, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := quickCheckOK(c.in); got != c.want {
			t.Errorf("quickCheckOK(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}
