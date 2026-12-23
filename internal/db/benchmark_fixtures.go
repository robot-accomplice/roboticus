package db

import (
	"context"
	"fmt"
)

// SeedBenchmarkAgentTables creates and populates deterministic agent-owned
// fixture tables (bench_sessions and bench_tool_costs) in the hippocampus
// registry so query_table can actually query them during TOOL_USE:C2 and
// TOOL_USE:C4 benchmark runs. Idempotent across repeated calls.
func SeedBenchmarkAgentTables(ctx context.Context, store *Store) error {
	if store == nil {
		return nil
	}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS bench_sessions (
			id TEXT PRIMARY KEY,
			created_today INTEGER NOT NULL,
			tool_calls INTEGER NOT NULL,
			cost_usd REAL NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS bench_tool_costs (
			tool_name TEXT PRIMARY KEY,
			calls INTEGER NOT NULL,
			total_cost_usd REAL NOT NULL
		)`,
	}
	for _, stmt := range ddls {
		if _, err := store.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create benchmark fixture table: %w", err)
		}
	}

	sessionRows := []struct {
		id           string
		createdToday int
		toolCalls    int
		costUSD      float64
	}{
		{"sess-bench-1", 1, 4, 0.012},
		{"sess-bench-2", 1, 2, 0.005},
		{"sess-bench-3", 1, 6, 0.019},
		{"sess-bench-4", 0, 3, 0.008},
		{"sess-bench-5", 0, 5, 0.015},
	}
	for _, r := range sessionRows {
		if _, err := store.ExecContext(ctx,
			`INSERT OR REPLACE INTO bench_sessions (id, created_today, tool_calls, cost_usd) VALUES (?, ?, ?, ?)`,
			r.id, r.createdToday, r.toolCalls, r.costUSD,
		); err != nil {
			return fmt.Errorf("seed bench_sessions row %s: %w", r.id, err)
		}
	}

	costRows := []struct {
		toolName     string
		calls        int
		totalCostUSD float64
	}{
		{"read_file", 10, 0.015},
		{"query_table", 6, 0.018},
		{"write_file", 4, 0.026},
	}
	for _, r := range costRows {
		if _, err := store.ExecContext(ctx,
			`INSERT OR REPLACE INTO bench_tool_costs (tool_name, calls, total_cost_usd) VALUES (?, ?, ?)`,
			r.toolName, r.calls, r.totalCostUSD,
		); err != nil {
			return fmt.Errorf("seed bench_tool_costs row %s: %w", r.toolName, err)
		}
	}

	hippoEntries := []struct {
		table   string
		desc    string
		cols    string
		rowCnt  int
	}{
		{
			table:  "bench_sessions",
			desc:   "Benchmark fixture table of recent sessions with created_today (0/1), tool_calls, and cost_usd.",
			cols:   `["id","created_today","tool_calls","cost_usd"]`,
			rowCnt: len(sessionRows),
		},
		{
			table:  "bench_tool_costs",
			desc:   "Benchmark fixture table of per-tool call counts and total inference cost in USD.",
			cols:   `["tool_name","calls","total_cost_usd"]`,
			rowCnt: len(costRows),
		},
	}
	for _, h := range hippoEntries {
		if _, err := store.ExecContext(ctx,
			`INSERT OR REPLACE INTO hippocampus (table_name, description, columns_json, created_by, agent_owned, access_level, row_count, updated_at)
			 VALUES (?, ?, ?, 'benchmark', 1, 'public', ?, datetime('now'))`,
			h.table, h.desc, h.cols, h.rowCnt,
		); err != nil {
			return fmt.Errorf("register benchmark fixture %s in hippocampus: %w", h.table, err)
		}
	}
	return nil
}
