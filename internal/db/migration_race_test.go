package db

import (
	"errors"
	"path/filepath"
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
func TestMigrationAlreadyApplied_ForgivesOnlyThePresentSchemaCases(t *testing.T) {
	for _, benign := range []string{
		"duplicate column name: tags",
		"table working_memory_new already exists",
		"index idx_foo already exists",
	} {
		if !migrationAlreadyApplied(errors.New(benign), "") {
			t.Errorf("%q means the schema change is already present and must be forgiven", benign)
		}
	}
	// The set stays NARROW. Broadening it would turn a genuinely broken migration into a silently
	// skipped one, and the daemon would come up on a schema it does not have -- worse than failing
	// to start, because it then fails later and somewhere else.
	for _, fatal := range []string{
		"no such table: sessions",
		"syntax error near SELECT",
		"database disk image is malformed",
		"UNIQUE constraint failed: sessions.id",
		"database is locked (5) (SQLITE_BUSY)",
		"", // an empty error string must not be read as benign
	} {
		if migrationAlreadyApplied(errors.New(fatal), "") {
			t.Errorf("%q is a REAL migration failure; forgiving it would boot the daemon on a schema it does not have", fatal)
		}
	}
	if migrationAlreadyApplied(nil, "") {
		t.Error("a nil error is not a benign migration failure")
	}
}

// A re-applied DROP COLUMN reports "no such column". It is forgiven only for the column the same
// file drops: that column being gone IS the migration's result. The same error for another column
// means the file is wrong (a typo, a wrong table), and forgiving it would record a migration that
// never ran.
func TestMigrationAlreadyApplied_ForgivesMissingColumnOnlyForTheDroppedColumn(t *testing.T) {
	drop := "ALTER TABLE turn_diagnostics DROP COLUMN verifier_retry_count;"
	if !migrationAlreadyApplied(errors.New(`SQL logic error: no such column: "verifier_retry_count" (1)`), drop) {
		t.Error("the dropped column is already gone: the drop is applied and must be forgiven")
	}
	if migrationAlreadyApplied(errors.New(`SQL logic error: no such column: "guard_retry_count" (1)`), drop) {
		t.Error("a missing column that this file does not drop is a broken migration and must stay fatal")
	}
	if migrationAlreadyApplied(errors.New(`SQL logic error: no such column: "verifier_retry_count" (1)`),
		"CREATE INDEX idx ON turn_diagnostics(verifier_retry_count);") {
		t.Error("a missing column in a file that drops nothing is a broken migration and must stay fatal")
	}
}
