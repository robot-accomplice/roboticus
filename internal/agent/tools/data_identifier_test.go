package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// The agent id becomes part of a table name in raw SQL. An id with a quote or a space must be
// refused before any statement is built, whatever the table name is.
func TestDataTools_RefuseAnAgentIDThatIsNoIdentifier(t *testing.T) {
	store := testutil.TempStore(t)
	tctx := &Context{Store: store, AgentID: `bot"; DROP TABLE sessions; --`}
	_, err := (&CreateTableTool{}).Execute(context.Background(),
		`{"name":"items","description":"d","columns":[{"name":"val","type":"TEXT"}]}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "agent id") {
		t.Fatalf("err = %v, want a refusal of the agent id", err)
	}
	var n int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatalf("sessions table: %v", err)
	}
}

// A valid identifier can be an SQL keyword. Every statement quotes it, so a column named
// "order" works through create, insert, alter and query.
func TestDataTools_QuoteKeywordIdentifiers(t *testing.T) {
	store := testutil.TempStore(t)
	tctx := &Context{Store: store, AgentID: "bot1"}
	ctx := context.Background()
	if _, err := (&CreateTableTool{}).Execute(ctx,
		`{"name":"group","description":"d","columns":[{"name":"order","type":"INTEGER"}]}`, tctx); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := (&InsertRowTool{}).Execute(ctx, `{"table":"group","data":{"order":3}}`, tctx); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if _, err := (&AlterTableTool{}).Execute(ctx,
		`{"table_name":"group","operation":"add_column","column":{"name":"select","type":"TEXT"}}`, tctx); err != nil {
		t.Fatalf("alter: %v", err)
	}
	if _, err := (&QueryTableTool{}).Execute(ctx, `{"table":"group"}`, tctx); err != nil {
		t.Fatalf("query: %v", err)
	}
}

// Chat channels intentionally omit AgentID (""). Data tools must default "" to "default"
// instead of failing with `agent id "" cannot name a table`.
func TestDataTools_EmptyAgentIDDefaultsToDefault(t *testing.T) {
	store := testutil.TempStore(t)
	tctx := &Context{Store: store, AgentID: ""}
	ctx := context.Background()
	if _, err := (&CreateTableTool{}).Execute(ctx,
		`{"name":"notes","description":"d","columns":[{"name":"body","type":"TEXT"}]}`, tctx); err != nil {
		t.Fatalf("create with empty AgentID: %v", err)
	}
	if _, err := (&InsertRowTool{}).Execute(ctx, `{"table":"notes","data":{"body":"ok"}}`, tctx); err != nil {
		t.Fatalf("insert with empty AgentID: %v", err)
	}
	res, err := (&QueryTableTool{}).Execute(ctx, `{"table":"notes"}`, tctx)
	if err != nil {
		t.Fatalf("query with empty AgentID: %v", err)
	}
	if !strings.Contains(res.Output, `"ok"`) {
		t.Fatalf("unexpected query output: %s", res.Output)
	}
}
