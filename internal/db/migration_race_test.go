package db

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A second process opening an ALREADY-MIGRATED database must not fail (KOP-114 (#348)).
//
// This is the case that actually happens under the project's own single-instance rule: a CLI
// command opening the state.db a daemon is already using. Before the fix, a re-applied
// table-creating migration reported "table already exists" and the open failed outright.
func TestMigrations_ConcurrentOpenOfAMigratedDatabaseSucceeds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "race.db")

	first, err := Open(path)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	_ = first.Close()

	const openers = 4
	var wg sync.WaitGroup
	errs := make([]error, openers)
	start := make(chan struct{})
	for i := 0; i < openers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			<-start
			store, err := Open(path)
			if err != nil {
				errs[n] = err
				return
			}
			_ = store.Close()
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("opener %d failed on an already-migrated database: %v", i, err)
		}
	}
}

// WHAT THIS DOES NOT COVER, measured rather than assumed.
//
// Several processes racing the FULL first-run migration set on an empty file still fails, on
// SQLITE_BUSY rather than on the "already exists" this change forgives. The busy_timeout is 30s and
// the failure returns in under half a second, so SQLite is refusing immediately rather than waiting:
// a write-upgrade deadlock, not contention that patience would clear.
//
// It is left unfixed deliberately, and the reasoning is worth recording rather than leaving as an
// omission. Closing it needs a cross-process lock around the whole pass. The obvious version --
// holding a transaction on writeDB for the duration -- DEADLOCKS, because writeDB is a single
// serialized connection (SetMaxOpenConns(1)) and the migrations that run inside would starve waiting
// for it; that was tried and reverted. A real fix therefore needs a lock OUTSIDE the connection
// (a file lock), which is new machinery for a configuration the project already forbids: running
// more than one instance against a state.db is a hard rule, not a supported topology.
//
// So the fixable half is fixed (the benign re-apply, above) and the unfixable half is named.
func TestStatementAlreadyApplied_ForgivesOnlyItsOwnObject(t *testing.T) {
	cases := []struct {
		stmt, err string
		want      bool
		why       string
	}{
		{"ALTER TABLE s ADD COLUMN tags TEXT;", "duplicate column name: tags", true, "the column this statement adds is there"},
		{"ALTER TABLE s ADD COLUMN tags TEXT;", "duplicate column name: tags_v2", false, "another column is not proof"},
		{"ALTER TABLE s ADD COLUMN tag TEXT;", "duplicate column name: tags", false, "a longer name is not the same column"},
		{"-- note\nCREATE TABLE IF NOT EXISTS wm (id TEXT);", "table wm already exists", true, "the table this statement creates is there"},
		{"CREATE TABLE wm_new (id TEXT);", "table wm already exists", false, "another table is not proof"},
		{"CREATE UNIQUE INDEX idx_foo ON t(a);", "index idx_foo already exists", true, "the index this statement creates is there"},
		{"CREATE TRIGGER trg AFTER INSERT ON t BEGIN SELECT 1; END;", "trigger trg already exists", true, "the trigger this statement creates is there"},
		{"ALTER TABLE td DROP COLUMN verifier_retry_count;", `SQL logic error: no such column: "verifier_retry_count" (1)`, true, "the column this statement drops is gone"},
		{"ALTER TABLE td DROP COLUMN verifier_retry_count;", `SQL logic error: no such column: "guard_retry_count" (1)`, false, "a missing column this statement does not drop is a broken migration"},
		{"CREATE INDEX idx ON td(verifier_retry_count);", `no such column: "verifier_retry_count"`, false, "a statement that drops nothing cannot be forgiven a missing column"},
		{"INSERT INTO t SELECT * FROM u;", "table t already exists", false, "a data statement is never forgiven"},
		{"CREATE TABLE t (id TEXT);", "database is locked (5) (SQLITE_BUSY)", false, "a real failure on a forgivable statement stays fatal"},
		{"CREATE TABLE t (id TEXT);", "", false, "an empty error is not proof"},
	}
	for _, c := range cases {
		if got := statementAlreadyApplied(c.stmt, errors.New(c.err)); got != c.want {
			t.Errorf("%q / %q = %v, want %v: %s", c.stmt, c.err, got, c.want, c.why)
		}
	}
	if statementAlreadyApplied("CREATE TABLE t (id TEXT);", nil) {
		t.Error("a nil error is not a benign migration failure")
	}
}

// The split comes from SQLite itself. A ';' in a comment, a string or a
// trigger body must not cut a statement, or a trigger file runs as fragments.
func TestSplitStatements_KeepsTriggerBodiesAndStringsWhole(t *testing.T) {
	sql := "-- a; comment\nCREATE TABLE t (v TEXT DEFAULT 'a;b');\n" +
		"CREATE TRIGGER trg AFTER INSERT ON t BEGIN\n  UPDATE t SET v = 'x;y';\n  SELECT CASE WHEN 1 THEN 1 END;\nEND;\n-- trailing comment\n"
	got, err := splitStatements(sql)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 statements (table, trigger), got %d: %q", len(got), got)
	}
	if !strings.Contains(got[1], "END;") || !strings.Contains(got[1], "UPDATE t") {
		t.Errorf("trigger body was cut: %q", got[1])
	}
}

// KOP-436: a re-applied file whose FIRST statement is already present must
// still run its later statements. The old runner skipped the whole file on the
// first benign error and recorded it as applied, so later columns, tables and
// indexes silently never existed.
func TestApplyMigration_RunsTheRestOfAPartlyPresentFile(t *testing.T) {
	s := testStore(t)
	mustExec(t, s, "CREATE TABLE k436 (id TEXT)")
	sql := "CREATE TABLE k436 (id TEXT);\nALTER TABLE k436 ADD COLUMN later TEXT;\n"
	if err := s.applyMigration("9436_test.sql", 9436, sql); err != nil {
		t.Fatalf("a present table is proven applied and must not stop the file: %v", err)
	}
	exists, err := s.columnExists("k436", "later")
	if err != nil || !exists {
		t.Fatalf("the statement after the forgiven one must run (exists=%v, err=%v)", exists, err)
	}
	if n := versionRows(t, s, 9436); n != 1 {
		t.Errorf("version 9436 recorded %d times, want 1", n)
	}
}

// KOP-436: any error that is not an exact "already applied" proof stops
// startup and records nothing, even after an earlier statement was forgiven.
func TestApplyMigration_FailsAndRecordsNothingOnARealError(t *testing.T) {
	s := testStore(t)
	mustExec(t, s, "CREATE TABLE k436b (id TEXT)")
	sql := "CREATE TABLE k436b (id TEXT);\nALTER TABLE no_such_table ADD COLUMN x TEXT;\n"
	if err := s.applyMigration("9437_test.sql", 9437, sql); err == nil {
		t.Fatal("a statement on a missing table is a broken migration and must fail")
	}
	if n := versionRows(t, s, 9437); n != 0 {
		t.Errorf("a failed migration was recorded %d times; it must not be recorded", n)
	}
}

// A version another process already recorded means that process committed the
// whole file. Nothing runs again, and the version is not recorded twice.
func TestApplyMigration_SkipsAVersionAlreadyRecorded(t *testing.T) {
	s := testStore(t)
	mustExec(t, s, "INSERT INTO schema_version (version) VALUES (9438)")
	if err := s.applyMigration("9438_test.sql", 9438, "CREATE TABLE k436c (id TEXT);"); err != nil {
		t.Fatal(err)
	}
	if n := versionRows(t, s, 9438); n != 1 {
		t.Errorf("version 9438 recorded %d times, want 1", n)
	}
	var tables int
	if err := s.writeDB.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name = 'k436c'").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Error("a migration another process recorded ran again")
	}
}

func versionRows(t *testing.T, s *Store, ver int) int {
	t.Helper()
	var n int
	if err := s.writeDB.QueryRow("SELECT COUNT(*) FROM schema_version WHERE version = ?", ver).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
