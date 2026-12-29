package db

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

var validAgentSQLIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)

// AgentTableName builds the fully-qualified SQLite table name for an
// agent-owned hippocampus table (`agent_<agentID>_<name>`). Shared between
// query_table/create_table and benchmark fixture seeding so names cannot drift.
//
// If name already starts with this agent's own prefix (`agent_<agentID>_`), it
// is accepted idempotently without double-prefixing (#316). A name carrying
// another agent's `agent_<other>_` prefix is refused.
func AgentTableName(agentID, name string) (string, error) {
	if !validAgentSQLIdentifier.MatchString(agentID) {
		return "", fmt.Errorf("agent id %q cannot name a table: alphanumeric and underscores only", agentID)
	}
	if !validAgentSQLIdentifier.MatchString(name) {
		return "", fmt.Errorf("table name must be alphanumeric and underscores only")
	}
	ownPrefix := fmt.Sprintf("agent_%s_", agentID)
	if strings.HasPrefix(name, ownPrefix) {
		short := strings.TrimPrefix(name, ownPrefix)
		if short == "" {
			return "", fmt.Errorf("table name must be non-empty after agent prefix")
		}
		return ownPrefix + short, nil
	}
	if strings.HasPrefix(name, "agent_") {
		return "", fmt.Errorf("table %q belongs to another agent; use your own table name", name)
	}
	return ownPrefix + name, nil
}

// ShortAgentTableName strips the internal `agent_<owner>_` prefix from an
// agent-owned table name so prompts and error messages show the short name
// that table tools expect (#316).
func ShortAgentTableName(tableName, owner string) string {
	if owner != "" {
		if prefix := "agent_" + owner + "_"; strings.HasPrefix(tableName, prefix) {
			if short := strings.TrimPrefix(tableName, prefix); short != "" {
				return short
			}
		}
	}
	return tableName
}

// SeedBenchmarkAgentTables creates and populates deterministic agent-owned
// fixture tables (bench_sessions and bench_tool_costs) under agentID (default
// "default") in the hippocampus registry using the exact table naming and
// object-list columns_json format that query_table reads. Idempotent.
func SeedBenchmarkAgentTables(ctx context.Context, store *Store, agentID string) error {
	if store == nil {
		return nil
	}
	if strings.TrimSpace(agentID) == "" {
		agentID = "default"
	}
	sessionsTable, err := AgentTableName(agentID, "bench_sessions")
	if err != nil {
		return fmt.Errorf("resolve bench_sessions table name: %w", err)
	}
	costsTable, err := AgentTableName(agentID, "bench_tool_costs")
	if err != nil {
		return fmt.Errorf("resolve bench_tool_costs table name: %w", err)
	}

	ddls := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS "%s" (
			id TEXT PRIMARY KEY,
			created_today INTEGER NOT NULL,
			tool_calls INTEGER NOT NULL,
			cost_usd REAL NOT NULL
		)`, sessionsTable),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS "%s" (
			tool_name TEXT PRIMARY KEY,
			calls INTEGER NOT NULL,
			total_cost_usd REAL NOT NULL
		)`, costsTable),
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
	insertSessionSQL := fmt.Sprintf(`INSERT OR REPLACE INTO "%s" (id, created_today, tool_calls, cost_usd) VALUES (?, ?, ?, ?)`, sessionsTable)
	for _, r := range sessionRows {
		if _, err := store.ExecContext(ctx, insertSessionSQL, r.id, r.createdToday, r.toolCalls, r.costUSD); err != nil {
			return fmt.Errorf("seed %s row %s: %w", sessionsTable, r.id, err)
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
	insertCostSQL := fmt.Sprintf(`INSERT OR REPLACE INTO "%s" (tool_name, calls, total_cost_usd) VALUES (?, ?, ?)`, costsTable)
	for _, r := range costRows {
		if _, err := store.ExecContext(ctx, insertCostSQL, r.toolName, r.calls, r.totalCostUSD); err != nil {
			return fmt.Errorf("seed %s row %s: %w", costsTable, r.toolName, err)
		}
	}

	hippoEntries := []struct {
		table  string
		desc   string
		cols   string
		rowCnt int
	}{
		{
			table:  sessionsTable,
			desc:   "Benchmark fixture table of recent sessions with created_today (0/1), tool_calls, and cost_usd.",
			cols:   `[{"name":"id","type":"TEXT"},{"name":"created_today","type":"INTEGER"},{"name":"tool_calls","type":"INTEGER"},{"name":"cost_usd","type":"REAL"}]`,
			rowCnt: len(sessionRows),
		},
		{
			table:  costsTable,
			desc:   "Benchmark fixture table of per-tool call counts and total inference cost in USD.",
			cols:   `[{"name":"tool_name","type":"TEXT"},{"name":"calls","type":"INTEGER"},{"name":"total_cost_usd","type":"REAL"}]`,
			rowCnt: len(costRows),
		},
	}
	for _, h := range hippoEntries {
		if _, err := store.ExecContext(ctx,
			`INSERT OR REPLACE INTO hippocampus (table_name, description, columns_json, created_by, agent_owned, access_level, row_count, updated_at)
			 VALUES (?, ?, ?, ?, 1, 'public', ?, datetime('now'))`,
			h.table, h.desc, h.cols, agentID, h.rowCnt,
		); err != nil {
			return fmt.Errorf("register benchmark fixture %s in hippocampus: %w", h.table, err)
		}
	}
	return nil
}
