package db

import (
	"strconv"
	"strings"
	"testing"
)

// TestMigrationVersionsAreUnique is the build-time guard for the dead-migration
// class: two files sharing a version prefix means the runner (which skips
// ver <= currentVersion, reading currentVersion once) silently drops the
// second on any DB already at that version. 051_model_policies and
// 051_semantic_fts_enrichment collided this way and the enrichment never ran on
// upgraded DBs. A duplicate must fail here, loudly, at build time.
func TestMigrationVersionsAreUnique(t *testing.T) {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	seen := map[int]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		parts := strings.SplitN(e.Name(), "_", 2)
		if len(parts) < 2 {
			continue
		}
		ver, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		if prev, ok := seen[ver]; ok {
			t.Fatalf("duplicate migration version %d: %q and %q — the second will be silently skipped on upgraded DBs", ver, prev, e.Name())
		}
		seen[ver] = e.Name()
	}
}

// TestSemanticFtsEnrichmentAppliesOnUpgradedDB reproduces the actual defect: on a
// DB already advanced past the old colliding version (51) the enrichment trigger
// is never (re)created. Simulating that DB, runMigrations must still apply the
// enrichment — which it only can once the migration carries a version above the
// installed max.
func TestSemanticFtsEnrichmentAppliesOnUpgradedDB(t *testing.T) {
	store := testStore(t)

	// Simulate an upgraded DB sitting at version 65 — one below the enrichment's
	// new version (066) and well past the old 51 collision — with the enriched
	// trigger absent. Reset schema_version deterministically so currentVersion is
	// exactly 65 regardless of what the fresh store already applied.
	if _, err := store.writeDB.Exec("DELETE FROM schema_version"); err != nil {
		t.Fatalf("reset version: %v", err)
	}
	if _, err := store.writeDB.Exec("INSERT INTO schema_version (version) VALUES (65)"); err != nil {
		t.Fatalf("seed version: %v", err)
	}
	if _, err := store.writeDB.Exec("DROP TRIGGER IF EXISTS semantic_memory_fts_ai"); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}

	if err := store.runMigrations(); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}

	var def string
	err := store.writeDB.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='trigger' AND name='semantic_memory_fts_ai'").Scan(&def)
	if err != nil {
		t.Fatalf("enriched semantic FTS trigger missing after migrations (dead migration not applied): %v", err)
	}
	// The enrichment indexes category + key + value; the pre-enrichment trigger
	// indexed only value. Require the key reference so we know the rich trigger
	// applied, not a value-only leftover.
	if !strings.Contains(def, "key") {
		t.Fatalf("semantic FTS trigger is not the enriched form (no key in corpus): %q", def)
	}
}
