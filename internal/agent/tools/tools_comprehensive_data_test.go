// Code organization: test file split by responsibility (~500-line cap).
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"roboticus/internal/testutil"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Data Tools (CreateTable, QueryTable, InsertRow)
// ---------------------------------------------------------------------------

func TestCreateTableTool_Properties(t *testing.T) {
	tool := &CreateTableTool{}
	if tool.Name() != "create_table" {
		t.Errorf("name = %q", tool.Name())
	}
	if tool.Risk() != RiskCaution {
		t.Errorf("risk = %v", tool.Risk())
	}

	var parsed map[string]any
	if err := json.Unmarshal(tool.ParameterSchema(), &parsed); err != nil {
		t.Fatalf("invalid schema JSON: %v", err)
	}
}

func TestCreateTableTool_NoStore(t *testing.T) {
	tool := &CreateTableTool{}
	_, err := tool.Execute(context.Background(),
		`{"name":"t","description":"d","columns":[{"name":"c","type":"TEXT"}]}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "database store not available") {
		t.Errorf("expected store error, got: %v", err)
	}
}

func TestCreateTableTool_InvalidJSON(t *testing.T) {
	tool := &CreateTableTool{}
	_, err := tool.Execute(context.Background(), `{bad`, &Context{Store: testutil.TempStore(t)})
	if err == nil {
		t.Error("expected error for invalid JSON")
	}
}

func TestCreateTableTool_InvalidName(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CreateTableTool{}
	tctx := &Context{Store: store, AgentID: "a1"}

	_, err := tool.Execute(context.Background(),
		`{"name":"bad-name!","description":"d","columns":[{"name":"c","type":"TEXT"}]}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "alphanumeric") {
		t.Errorf("expected name validation error, got: %v", err)
	}
}

func TestCreateTableTool_EmptyDescription(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CreateTableTool{}
	tctx := &Context{Store: store, AgentID: "a1"}

	_, err := tool.Execute(context.Background(),
		`{"name":"t","description":"  ","columns":[{"name":"c","type":"TEXT"}]}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "description is required") {
		t.Errorf("expected description error, got: %v", err)
	}
}

func TestCreateTableTool_NoColumns(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CreateTableTool{}
	tctx := &Context{Store: store, AgentID: "a1"}

	_, err := tool.Execute(context.Background(),
		`{"name":"t","description":"d","columns":[]}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "at least one column") {
		t.Errorf("expected columns error, got: %v", err)
	}
}

func TestCreateTableTool_InvalidColumnName(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CreateTableTool{}
	tctx := &Context{Store: store, AgentID: "a1"}

	_, err := tool.Execute(context.Background(),
		`{"name":"t","description":"d","columns":[{"name":"bad col!","type":"TEXT"}]}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "alphanumeric") {
		t.Errorf("expected column name error, got: %v", err)
	}
}

func TestCreateTableTool_InvalidColumnType(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CreateTableTool{}
	tctx := &Context{Store: store, AgentID: "a1"}

	_, err := tool.Execute(context.Background(),
		`{"name":"t","description":"d","columns":[{"name":"c","type":"VARCHAR"}]}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("expected type error, got: %v", err)
	}
}

func TestCreateTableTool_Success(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &CreateTableTool{}
	tctx := &Context{Store: store, AgentID: "testbot"}

	result, err := tool.Execute(context.Background(),
		`{"name":"notes","description":"Agent notes","columns":[{"name":"title","type":"TEXT"},{"name":"priority","type":"INTEGER"}]}`, tctx)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(result.Output, "Created table") {
		t.Errorf("output = %q", result.Output)
	}
	if !strings.Contains(result.Output, "2 columns") {
		t.Errorf("output should mention column count, got: %q", result.Output)
	}
}

func TestQueryTableTool_Properties(t *testing.T) {
	tool := &QueryTableTool{}
	if tool.Name() != "query_table" {
		t.Errorf("name = %q", tool.Name())
	}
	if tool.Risk() != RiskCaution {
		t.Errorf("risk = %v", tool.Risk())
	}
}

func TestQueryTableTool_NoStore(t *testing.T) {
	tool := &QueryTableTool{}
	_, err := tool.Execute(context.Background(), `{"table":"t"}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "database store not available") {
		t.Errorf("expected store error, got: %v", err)
	}
}

func TestQueryTableTool_InvalidTableName(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &QueryTableTool{}
	_, err := tool.Execute(context.Background(), `{"table":"bad-name!"}`, &Context{Store: store, AgentID: "a"})
	if err == nil || !strings.Contains(err.Error(), "alphanumeric") {
		t.Errorf("expected name error, got: %v", err)
	}
}

func TestQueryTableTool_TableNotRegistered(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &QueryTableTool{}
	_, err := tool.Execute(context.Background(), `{"table":"missing"}`, &Context{Store: store, AgentID: "a"})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected not found error, got: %v", err)
	}
}

func TestInsertRowTool_Properties(t *testing.T) {
	tool := &InsertRowTool{}
	if tool.Name() != "insert_row" {
		t.Errorf("name = %q", tool.Name())
	}
	if tool.Risk() != RiskCaution {
		t.Errorf("risk = %v", tool.Risk())
	}
}

func TestInsertRowTool_NoStore(t *testing.T) {
	tool := &InsertRowTool{}
	_, err := tool.Execute(context.Background(), `{"table":"t","data":{"c":"v"}}`, &Context{})
	if err == nil || !strings.Contains(err.Error(), "database store not available") {
		t.Errorf("expected store error, got: %v", err)
	}
}

func TestInsertRowTool_EmptyData(t *testing.T) {
	store := testutil.TempStore(t)
	tool := &InsertRowTool{}
	_, err := tool.Execute(context.Background(), `{"table":"t","data":{}}`, &Context{Store: store, AgentID: "a"})
	if err == nil || !strings.Contains(err.Error(), "at least one column") {
		t.Errorf("expected empty data error, got: %v", err)
	}
}

func TestInsertRowTool_InvalidColumnName(t *testing.T) {
	store := testutil.TempStore(t)
	// First create the table so it exists in hippocampus
	ct := &CreateTableTool{}
	tctx := &Context{Store: store, AgentID: "testbot"}
	_, _ = ct.Execute(context.Background(),
		`{"name":"items","description":"d","columns":[{"name":"val","type":"TEXT"}]}`, tctx)

	tool := &InsertRowTool{}
	_, err := tool.Execute(context.Background(), `{"table":"items","data":{"bad col!":"v"}}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "alphanumeric") {
		t.Errorf("expected column name error, got: %v", err)
	}
}

func TestInsertRowTool_UnregisteredColumn(t *testing.T) {
	store := testutil.TempStore(t)
	ct := &CreateTableTool{}
	tctx := &Context{Store: store, AgentID: "testbot"}
	_, _ = ct.Execute(context.Background(),
		`{"name":"items2","description":"d","columns":[{"name":"val","type":"TEXT"}]}`, tctx)

	tool := &InsertRowTool{}
	_, err := tool.Execute(context.Background(), `{"table":"items2","data":{"nonexistent":"v"}}`, tctx)
	if err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Errorf("expected unregistered column error, got: %v", err)
	}
}

// Integration: create table, insert rows, query them.
func TestDataTools_Integration(t *testing.T) {
	store := testutil.TempStore(t)
	tctx := &Context{Store: store, AgentID: "bot1"}

	// Create table
	ct := &CreateTableTool{}
	_, err := ct.Execute(context.Background(),
		`{"name":"logs","description":"Event logs","columns":[{"name":"msg","type":"TEXT"},{"name":"level","type":"INTEGER"}]}`, tctx)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}

	// Insert rows
	it := &InsertRowTool{}
	_, err = it.Execute(context.Background(), `{"table":"logs","data":{"msg":"hello","level":1}}`, tctx)
	if err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	_, err = it.Execute(context.Background(), `{"table":"logs","data":{"msg":"world","level":2}}`, tctx)
	if err != nil {
		t.Fatalf("insert 2: %v", err)
	}

	// Query all
	qt := &QueryTableTool{}
	result, err := qt.Execute(context.Background(), `{"table":"logs"}`, tctx)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(result.Output), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rows) != 2 {
		t.Errorf("expected 2 rows, got %d", len(rows))
	}

	// Query with WHERE
	result, err = qt.Execute(context.Background(), `{"table":"logs","query":"level = 2"}`, tctx)
	if err != nil {
		t.Fatalf("query with where: %v", err)
	}
	if err := json.Unmarshal([]byte(result.Output), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rows) != 1 {
		t.Errorf("expected 1 row with level=2, got %d", len(rows))
	}

	// Query with a parameterized string predicate.
	result, err = qt.Execute(context.Background(), `{"table":"logs","query":"msg LIKE \"wor%\" AND level >= 2"}`, tctx)
	if err != nil {
		t.Fatalf("query with bounded predicates: %v", err)
	}
	if err := json.Unmarshal([]byte(result.Output), &rows); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rows) != 1 || rows[0]["msg"] != "world" {
		t.Errorf("expected world row from bounded predicate, got %#v", rows)
	}

	// Query empty result
	result, err = qt.Execute(context.Background(), `{"table":"logs","query":"level = 999"}`, tctx)
	if err != nil {
		t.Fatalf("query empty: %v", err)
	}
	if result.Output != "[]" {
		t.Errorf("expected empty array, got: %q", result.Output)
	}
}

func TestQueryTableTool_RejectsRawSQLPredicateInjection(t *testing.T) {
	store := testutil.TempStore(t)
	tctx := &Context{Store: store, AgentID: "bot1"}

	ct := &CreateTableTool{}
	_, err := ct.Execute(context.Background(),
		`{"name":"logs","description":"Event logs","columns":[{"name":"msg","type":"TEXT"},{"name":"level","type":"INTEGER"}]}`, tctx)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}

	qt := &QueryTableTool{}
	_, err = qt.Execute(context.Background(),
		`{"table":"logs","query":"level = 2 UNION SELECT name, sql FROM sqlite_master"}`, tctx)
	if err == nil {
		t.Fatal("expected raw SQL injection predicate to be rejected")
	}
	if !strings.Contains(err.Error(), "invalid query predicate") {
		t.Fatalf("error = %q, want invalid query predicate", err)
	}
}

func TestQueryTableTool_RejectsUnregisteredPredicateColumn(t *testing.T) {
	store := testutil.TempStore(t)
	tctx := &Context{Store: store, AgentID: "bot1"}

	ct := &CreateTableTool{}
	_, err := ct.Execute(context.Background(),
		`{"name":"logs","description":"Event logs","columns":[{"name":"msg","type":"TEXT"}]}`, tctx)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}

	qt := &QueryTableTool{}
	_, err = qt.Execute(context.Background(), `{"table":"logs","query":"secret = 'x'"}`, tctx)
	if err == nil {
		t.Fatal("expected unregistered predicate column to be rejected")
	}
	if !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("error = %q, want unregistered column", err)
	}
}

func TestQueryTableTool_LimitClamped(t *testing.T) {
	store := testutil.TempStore(t)
	tctx := &Context{Store: store, AgentID: "bot1"}

	ct := &CreateTableTool{}
	_, _ = ct.Execute(context.Background(),
		`{"name":"lim","description":"d","columns":[{"name":"v","type":"TEXT"}]}`, tctx)

	it := &InsertRowTool{}
	for i := 0; i < 3; i++ {
		_, _ = it.Execute(context.Background(),
			fmt.Sprintf(`{"table":"lim","data":{"v":"row%d"}}`, i), tctx)
	}

	qt := &QueryTableTool{}
	// limit 0 should be clamped to 50
	result, err := qt.Execute(context.Background(), `{"table":"lim","limit":0}`, tctx)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	var rows []map[string]any
	_ = json.Unmarshal([]byte(result.Output), &rows)
	if len(rows) != 3 {
		t.Errorf("expected 3 rows (limit clamped to 50), got %d", len(rows))
	}
}
