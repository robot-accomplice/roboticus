package db

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSchemaGuard_RefusesNewerDatabaseAndHonorsOverride(t *testing.T) {
	SetAllowNewerSchema(false)
	t.Cleanup(func() { SetAllowNewerSchema(false) })

	dbPath := filepath.Join(t.TempDir(), "roboticus.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open initial: %v", err)
	}
	futureVer := MaxEmbeddedSchemaVersion() + 10
	if _, err := store.writeDB.Exec(`INSERT INTO schema_version(version) VALUES (?)`, futureVer); err != nil {
		_ = store.Close()
		t.Fatalf("seed future schema_version: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close initial: %v", err)
	}

	// Reopening with default settings must fail closed and name both versions.
	if reopened, err := Open(dbPath); err == nil {
		_ = reopened.Close()
		t.Fatalf("expected Open to refuse newer schema version %d", futureVer)
	} else {
		if !errors.Is(err, ErrNewerDatabaseSchema) {
			t.Fatalf("expected ErrNewerDatabaseSchema, got %v", err)
		}
		if !strings.Contains(err.Error(), "database schema version") || !strings.Contains(err.Error(), "highest migration") {
			t.Fatalf("expected error to name both versions, got %q", err.Error())
		}
	}

	// With --allow-newer-schema override, reopening must succeed.
	SetAllowNewerSchema(true)
	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("expected Open with allow-newer-schema to succeed, got %v", err)
	}
	gotVer, err := reopened.CurrentSchemaVersion()
	if err != nil {
		_ = reopened.Close()
		t.Fatalf("CurrentSchemaVersion: %v", err)
	}
	if gotVer != futureVer {
		_ = reopened.Close()
		t.Fatalf("CurrentSchemaVersion = %d, want %d", gotVer, futureVer)
	}
	_ = reopened.Close()
}
