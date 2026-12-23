package db

import (
	"context"
	"encoding/json"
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

	if err := SeedBenchmarkAgentTables(ctx, store, "default"); err != nil {
		t.Fatalf("first SeedBenchmarkAgentTables: %v", err)
	}
	// Idempotent on second call.
	if err := SeedBenchmarkAgentTables(ctx, store, "default"); err != nil {
		t.Fatalf("second SeedBenchmarkAgentTables: %v", err)
	}

	var todayCount int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_default_bench_sessions WHERE created_today = 1`).Scan(&todayCount); err != nil {
		t.Fatalf("query agent_default_bench_sessions: %v", err)
	}
	if todayCount != 3 {
		t.Fatalf("agent_default_bench_sessions created_today=1 count = %d, want 3", todayCount)
	}

	for _, table := range []string{"agent_default_bench_sessions", "agent_default_bench_tool_costs"} {
		var colsJSON string
		if err := store.QueryRowContext(ctx,
			`SELECT columns_json FROM hippocampus WHERE table_name = ? AND agent_owned = 1`, table,
		).Scan(&colsJSON); err != nil {
			t.Fatalf("hippocampus lookup %s: %v", table, err)
		}
		var cols []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(colsJSON), &cols); err != nil {
			t.Fatalf("columns_json for %s must unmarshal as [{name,type}]: %v (raw=%s)", table, err, colsJSON)
		}
		if len(cols) == 0 {
			t.Fatalf("columns_json for %s is empty", table)
		}
	}
}
