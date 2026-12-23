package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSeedBenchmarkAgentTables_RegistersAgentOwnedTablesAndRows(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "bench.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	if err := SeedBenchmarkAgentTables(ctx, store); err != nil {
		t.Fatalf("first SeedBenchmarkAgentTables: %v", err)
	}
	// Idempotent on second call.
	if err := SeedBenchmarkAgentTables(ctx, store); err != nil {
		t.Fatalf("second SeedBenchmarkAgentTables: %v", err)
	}

	var todayCount int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM bench_sessions WHERE created_today = 1`).Scan(&todayCount); err != nil {
		t.Fatalf("query bench_sessions: %v", err)
	}
	if todayCount != 3 {
		t.Fatalf("bench_sessions created_today=1 count = %d, want 3", todayCount)
	}

	var owned int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM hippocampus WHERE table_name IN ('bench_sessions','bench_tool_costs') AND agent_owned = 1`).Scan(&owned); err != nil {
		t.Fatalf("query hippocampus: %v", err)
	}
	if owned != 2 {
		t.Fatalf("agent-owned benchmark tables registered = %d, want 2", owned)
	}
}
