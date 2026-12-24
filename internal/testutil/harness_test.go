package testutil

import (
	"context"
	"testing"
)

func TestTempStore_ClonesIndependentMigratedStores(t *testing.T) {
	ctx := context.Background()
	first := TempStore(t)
	second := TempStore(t)

	if _, err := first.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, "first", "test", "agent", "now", "now"); err != nil {
		t.Fatalf("insert first store session: %v", err)
	}

	var count int
	if err := second.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE id = ?`, "first").Scan(&count); err != nil {
		t.Fatalf("query second store session isolation: %v", err)
	}
	if count != 0 {
		t.Fatalf("stores are not isolated: second store saw %d rows inserted into first store", count)
	}

	var version int
	if err := second.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_version`).Scan(&version); err != nil {
		t.Fatalf("query schema version: %v", err)
	}
	if version == 0 {
		t.Fatalf("expected migrated schema version, got %d", version)
	}
}
