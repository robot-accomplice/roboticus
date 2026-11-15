package db

import (
	"testing"
)

// The defect KOP-330 names: a migration whose version is BELOW one already applied must still run.
//
// Branches take the next free number and merge in review order, so a database that has applied 108
// can still meet 107 for the first time. A MAX(version) cursor skips it permanently and in silence
// -- no error, no log line, nothing in the repository to show the file never ran. The runner must
// decide from the SET of applied versions instead.
//
// The simulation deletes one migration's row from an otherwise fully migrated database. That is the
// same state a late merge produces: the file is present and unapplied while higher versions are
// recorded. Under the old cursor the row never comes back.
func TestRunMigrations_AppliesAMigrationNumberedBelowOneAlreadyApplied(t *testing.T) {
	store := testStore(t)

	// 94 is mid-range: well above the seeded baseline and well below the highest migration, so a
	// high-water cursor has no reason to reach it.
	const missing = 94

	var highest int
	if err := store.writeDB.QueryRow("SELECT MAX(version) FROM schema_version").Scan(&highest); err != nil {
		t.Fatalf("read highest version: %v", err)
	}
	if highest <= missing {
		t.Fatalf("highest applied version is %d: the test needs a migration above %d to be meaningful", highest, missing)
	}

	if _, err := store.writeDB.Exec("DELETE FROM schema_version WHERE version = ?", missing); err != nil {
		t.Fatalf("remove version row: %v", err)
	}

	if err := store.runMigrations(); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}

	var count int
	if err := store.writeDB.QueryRow(
		"SELECT COUNT(*) FROM schema_version WHERE version = ?", missing).Scan(&count); err != nil {
		t.Fatalf("read version row: %v", err)
	}
	if count == 0 {
		t.Errorf("migration %d was skipped although it is unapplied: a version below the highest applied one is dropped silently", missing)
	}
}

// The baseline guard. initSchema folds every migration up to embeddedSchemaVersion into one
// statement and records a single row for it, so those migrations have no rows of their own. An
// applied-set runner that ignored the baseline would re-run all of them on every fresh database.
func TestRunMigrations_DoesNotRerunTheSchemaFoldedIntoTheInitialDDL(t *testing.T) {
	store := testStore(t)

	var baseline int
	if err := store.writeDB.QueryRow("SELECT MIN(version) FROM schema_version").Scan(&baseline); err != nil {
		t.Fatalf("read baseline: %v", err)
	}
	if baseline != embeddedSchemaVersion {
		t.Fatalf("baseline is %d, want the seeded embeddedSchemaVersion %d", baseline, embeddedSchemaVersion)
	}

	var below int
	if err := store.writeDB.QueryRow(
		"SELECT COUNT(*) FROM schema_version WHERE version < ?", baseline).Scan(&below); err != nil {
		t.Fatalf("count rows below baseline: %v", err)
	}
	if below != 0 {
		t.Fatalf("%d migrations below the baseline are recorded: they were re-run against the initial schema", below)
	}

	// A second pass must be a no-op: nothing below the baseline, nothing already recorded.
	before := countVersionRows(t, store)
	if err := store.runMigrations(); err != nil {
		t.Fatalf("second runMigrations: %v", err)
	}
	if after := countVersionRows(t, store); after != before {
		t.Errorf("a second migration pass wrote %d new version rows; it must apply nothing", after-before)
	}
}

func countVersionRows(t *testing.T, store *Store) int {
	t.Helper()
	var n int
	if err := store.writeDB.QueryRow("SELECT COUNT(*) FROM schema_version").Scan(&n); err != nil {
		t.Fatalf("count version rows: %v", err)
	}
	return n
}
