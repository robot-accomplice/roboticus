package db

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// The internal/db suite opens a migrated store dozens of times. Running all 77 migrations per open
// through the pure-Go modernc SQLite driver is the dominant cost of the package, and on the slow
// macOS-arm64 CI runner the cumulative migration time pushed the package past its 20m test timeout
// (it runs ~22s locally, but the runner is ~an order of magnitude slower for this workload). Migrate
// ONCE into a template database and copy the file per test: the copy is already at the latest
// schema_version, so Open applies zero migrations and returns fast. This is a deterministic setup-cost
// fix (the eliminate-flaky-tests way), not a timeout bump.

var (
	dbTemplateOnce sync.Once
	dbTemplatePath string
	dbTemplateDir  string
	dbTemplateErr  error
)

// migratedTemplateDBPath returns the path to a fully-migrated template DB, building it once per package
// test run.
func migratedTemplateDBPath(t *testing.T) string {
	t.Helper()
	dbTemplateOnce.Do(buildMigratedTemplate)
	if dbTemplateErr != nil {
		t.Fatalf("build migrated DB template: %v", dbTemplateErr)
	}
	return dbTemplatePath
}

func buildMigratedTemplate() {
	dir, err := os.MkdirTemp("", "rbt-db-template")
	if err != nil {
		dbTemplateErr = err
		return
	}
	dbTemplateDir = dir
	p := filepath.Join(dir, "template.db")
	s, err := Open(p)
	if err != nil {
		dbTemplateErr = err
		return
	}
	// Fold the WAL back into the main file so a plain file copy is a self-contained, fully-migrated DB
	// (no -wal/-shm sidecars needed by the copy).
	if _, err := s.writeDB.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		_ = s.Close()
		dbTemplateErr = err
		return
	}
	if err := s.Close(); err != nil {
		dbTemplateErr = err
		return
	}
	dbTemplatePath = p
}

// openTestStore returns a *Store backed by a fresh copy of the migrated template DB, isolated per test.
// The copy skips the migration suite (already applied), so setup is a file copy rather than 77 migrations.
func openTestStore(t *testing.T) *Store {
	t.Helper()
	tmpl := migratedTemplateDBPath(t)
	dst := filepath.Join(t.TempDir(), "test.db")
	data, err := os.ReadFile(tmpl)
	if err != nil {
		t.Fatalf("read db template: %v", err)
	}
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatalf("write db copy: %v", err)
	}
	store, err := Open(dst)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// TestMain removes the shared migrated-template directory after the package's tests complete.
func TestMain(m *testing.M) {
	code := m.Run()
	if dbTemplateDir != "" {
		_ = os.RemoveAll(dbTemplateDir)
	}
	os.Exit(code)
}
