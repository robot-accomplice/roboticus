package db

import (
	"strings"
	"testing"
	"testing/fstest"
)

// Two files that claim one version number is a build mistake. The runner reads the applied set
// once, so on a database that recorded the number the second file never runs, and on a fresh one
// both run and the version is recorded twice. Boot must stop and name both files (KOP-378).
func TestRunMigrations_DuplicateVersionFailsBootWithBothNames(t *testing.T) {
	s := testStore(t)
	fsys := fstest.MapFS{
		"migrations/9501_first.sql":  {Data: []byte("CREATE TABLE k378a (id TEXT);")},
		"migrations/9501_second.sql": {Data: []byte("CREATE TABLE k378b (id TEXT);")},
	}
	err := s.runMigrationsFrom(fsys)
	if err == nil {
		t.Fatal("two migrations with one version must fail the boot")
	}
	for _, name := range []string{"9501_first.sql", "9501_second.sql"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
	if n := versionRows(t, s, 9501); n != 0 {
		t.Errorf("a rejected migration set recorded version 9501 %d times", n)
	}
}

// INSERT OR IGNORE only ignores a constraint conflict. Without a unique index on version there is
// no conflict, and a second insert adds a second row (KOP-371).
func TestSchemaVersion_SecondInsertOfAVersionAddsNoRow(t *testing.T) {
	s := testStore(t)
	for i := 0; i < 2; i++ {
		mustExec(t, s, "INSERT OR IGNORE INTO schema_version (version) VALUES (9502)")
	}
	if n := versionRows(t, s, 9502); n != 1 {
		t.Errorf("version 9502 recorded %d times, want 1", n)
	}
}

// A database that booted before the index existed can hold duplicate rows. Boot must remove them
// and add the index, and doing it again must change nothing.
func TestSchemaVersion_DedupeOfExistingDuplicatesIsIdempotent(t *testing.T) {
	s := testStore(t)
	mustExec(t, s, "DROP INDEX IF EXISTS "+schemaVersionUniqueIndex)
	// Use an in-range migration version so the newer-schema guard (KOP-319) does not reject the DB.
	const dupVersion = 40
	mustExec(t, s, "INSERT INTO schema_version (version) VALUES (40), (40), (40)")

	for i := 0; i < 2; i++ {
		if err := s.runMigrations(); err != nil {
			t.Fatalf("boot %d on a database with duplicate versions: %v", i+1, err)
		}
		if n := versionRows(t, s, dupVersion); n != 1 {
			t.Errorf("boot %d: version %d recorded %d times, want 1", i+1, dupVersion, n)
		}
	}
	var dupes int
	if err := s.writeDB.QueryRow(
		"SELECT COUNT(*) FROM (SELECT version FROM schema_version GROUP BY version HAVING COUNT(*) > 1)").Scan(&dupes); err != nil {
		t.Fatal(err)
	}
	if dupes != 0 {
		t.Errorf("%d versions still recorded more than once", dupes)
	}
}
