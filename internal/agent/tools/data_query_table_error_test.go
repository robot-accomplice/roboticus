package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

func TestQueryTable_UnknownTableListsRegisteredTables(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	tctx := &Context{AgentID: "default", Store: store}

	// 1. When no tables are registered, error states none are available.
	_, err := (&QueryTableTool{}).Execute(ctx, `{"table":"sessions"}`, tctx)
	if err == nil {
		t.Fatal("expected unknown table error")
	}
	if !strings.Contains(err.Error(), "available tables: none") {
		t.Fatalf("expected available tables: none in error, got: %v", err)
	}

	// 2. When agent-owned tables exist, error lists their short names.
	for _, name := range []string{"agent_default_notes", "agent_default_tasks"} {
		if _, execErr := store.ExecContext(ctx,
			`INSERT INTO hippocampus (table_name, description, agent_owned, columns_json) VALUES (?, '', 1, '[]')`, name); execErr != nil {
			t.Fatalf("seed hippocampus %s: %v", name, execErr)
		}
	}
	_, err = (&QueryTableTool{}).Execute(ctx, `{"table":"sessions"}`, tctx)
	if err == nil {
		t.Fatal("expected unknown table error")
	}
	if !strings.Contains(err.Error(), "notes") || !strings.Contains(err.Error(), "tasks") {
		t.Fatalf("expected registered table names in error, got: %v", err)
	}
}
