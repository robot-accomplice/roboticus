package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
)

func TestQueryTableTool_ReadsSeededBenchmarkTablesForDefaultAgent(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "bench.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx := context.Background()
	if err := db.SeedBenchmarkAgentTables(ctx, store, "default"); err != nil {
		t.Fatalf("SeedBenchmarkAgentTables: %v", err)
	}

	tool := &QueryTableTool{}
	tctx := &Context{
		AgentID: "default",
		Store:   store,
	}

	// Query bench_sessions with predicate created_today = 1 -> expect 3 rows.
	res, err := tool.Execute(ctx, `{"table":"bench_sessions","query":"created_today = 1"}`, tctx)
	if err != nil {
		t.Fatalf("query_table bench_sessions failed: %v", err)
	}
	var sessionRows []map[string]any
	if err := json.Unmarshal([]byte(res.Output), &sessionRows); err != nil {
		t.Fatalf("unmarshal bench_sessions output: %v (raw=%s)", err, res.Output)
	}
	if len(sessionRows) != 3 {
		t.Fatalf("bench_sessions created_today=1 rows = %d, want 3 (raw=%s)", len(sessionRows), res.Output)
	}

	// Query bench_tool_costs -> expect 3 rows.
	costRes, err := tool.Execute(ctx, `{"table":"bench_tool_costs"}`, tctx)
	if err != nil {
		t.Fatalf("query_table bench_tool_costs failed: %v", err)
	}
	var costRows []map[string]any
	if err := json.Unmarshal([]byte(costRes.Output), &costRows); err != nil {
		t.Fatalf("unmarshal bench_tool_costs output: %v (raw=%s)", err, costRes.Output)
	}
	if len(costRows) != 3 {
		t.Fatalf("bench_tool_costs rows = %d, want 3 (raw=%s)", len(costRows), costRes.Output)
	}

	// #316: full prefixed name for the SAME agent must return the same 3 rows.
	prefixedRes, err := tool.Execute(ctx, `{"table":"agent_default_bench_sessions","query":"created_today = 1"}`, tctx)
	if err != nil {
		t.Fatalf("query_table with own prefixed name failed: %v", err)
	}
	var prefixedRows []map[string]any
	if err := json.Unmarshal([]byte(prefixedRes.Output), &prefixedRows); err != nil {
		t.Fatalf("unmarshal prefixed bench_sessions output: %v", err)
	}
	if len(prefixedRows) != 3 {
		t.Fatalf("prefixed bench_sessions rows = %d, want 3", len(prefixedRows))
	}

	// #316: a table name carrying another agent's prefix must be refused.
	if _, err := tool.Execute(ctx, `{"table":"agent_other_bench_sessions"}`, tctx); err == nil {
		t.Fatal("expected query_table to refuse another agent's prefixed table name")
	}

	// #316: [Database] CompactSummary must show short names, not agent_default_* prefixes.
	hippo := db.NewHippocampusRegistry(store)
	summary, err := hippo.CompactSummary(ctx)
	if err != nil {
		t.Fatalf("CompactSummary: %v", err)
	}
	if !strings.Contains(summary, "- bench_sessions (5 rows)") {
		t.Errorf("CompactSummary missing short table name:\n%s", summary)
	}
	if strings.Contains(summary, "agent_default_bench_sessions") {
		t.Errorf("CompactSummary must not expose internal agent_default_ prefix:\n%s", summary)
	}
}
