package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"kopos/internal/db"
)

// validIdentifier matches safe SQL identifiers (alphanumeric + underscore).
var validIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)

// allowedColumnTypes lists the SQLite types agents may use.
var allowedColumnTypes = map[string]bool{
	"TEXT":    true,
	"INTEGER": true,
	"REAL":    true,
	"BLOB":    true,
}

const maxAgentTables = 50
const maxColumns = 64

// agentTableName builds the fully-qualified agent table name. The agent id is part of an SQL
// identifier, so it must pass validIdentifier like the table name: an id is configured, not
// typed by the model, but one with a quote or a space would otherwise reach the statement.
// Every statement still quotes the name (quoteIdentifier).
func agentTableName(agentID, name string) (string, error) {
	if !validIdentifier.MatchString(agentID) {
		return "", fmt.Errorf("agent id %q cannot name a table: alphanumeric and underscores only", agentID)
	}
	if !validIdentifier.MatchString(name) {
		return "", fmt.Errorf("table name must be alphanumeric and underscores only")
	}
	return fmt.Sprintf("agent_%s_%s", agentID, name), nil
}

// quoteIdentifier quotes an SQL identifier. A valid name can still be a keyword ("order").
func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// --- CreateTableTool ---

// CreateTableTool lets the agent create its own relational tables.
type CreateTableTool struct{}

func (t *CreateTableTool) Name() string        { return "create_table" }
func (t *CreateTableTool) Description() string { return "Create a new agent-owned relational table." }
func (t *CreateTableTool) Risk() RiskLevel     { return RiskCaution }
func (t *CreateTableTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"name":        {"type": "string", "description": "Table name (alphanumeric and underscores only)"},
			"description": {"type": "string", "description": "What this table stores"},
			"columns": {
				"type": "array",
				"items": {
					"type": "object",
					"properties": {
						"name": {"type": "string", "description": "Column name"},
						"type": {"type": "string", "enum": ["TEXT", "INTEGER", "REAL", "BLOB"], "description": "Column type"}
					},
					"required": ["name", "type"]
				},
				"description": "Column definitions"
			}
		},
		"required": ["name", "description", "columns"]
	}`)
}

func (t *CreateTableTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Columns     []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"columns"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}

	// Validate table name.
	if !validIdentifier.MatchString(args.Name) {
		return nil, fmt.Errorf("table name must be alphanumeric and underscores only")
	}
	if strings.TrimSpace(args.Description) == "" {
		return nil, fmt.Errorf("description is required")
	}

	// Validate columns.
	if len(args.Columns) == 0 {
		return nil, fmt.Errorf("at least one column is required")
	}
	if len(args.Columns) > maxColumns {
		return nil, fmt.Errorf("maximum %d columns allowed", maxColumns)
	}
	for _, col := range args.Columns {
		if !validIdentifier.MatchString(col.Name) {
			return nil, fmt.Errorf("column name %q must be alphanumeric and underscores only", col.Name)
		}
		if !allowedColumnTypes[strings.ToUpper(col.Type)] {
			return nil, fmt.Errorf("column type %q not allowed; use TEXT, INTEGER, REAL, or BLOB", col.Type)
		}
	}

	// Check table count limit.
	var count int
	err := tctx.Store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hippocampus WHERE created_by = ? AND agent_owned = 1`,
		tctx.AgentID).Scan(&count)
	if err != nil {
		return nil, fmt.Errorf("count agent tables: %w", err)
	}
	if count >= maxAgentTables {
		return nil, fmt.Errorf("agent table limit reached (%d/%d)", count, maxAgentTables)
	}

	tableName, err := agentTableName(tctx.AgentID, args.Name)
	if err != nil {
		return nil, err
	}

	// Build CREATE TABLE statement.
	var colDefs []string
	for _, col := range args.Columns {
		colDefs = append(colDefs, fmt.Sprintf("%s %s", quoteIdentifier(col.Name), strings.ToUpper(col.Type)))
	}
	createSQL := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (id TEXT PRIMARY KEY, created_at TEXT NOT NULL DEFAULT (datetime('now')), %s)",
		quoteIdentifier(tableName), strings.Join(colDefs, ", "))

	if _, err := tctx.Store.ExecContext(ctx, createSQL); err != nil {
		return nil, fmt.Errorf("create table: %w", err)
	}

	// Register in hippocampus.
	colsJSON, err := json.Marshal(args.Columns)
	if err != nil {
		return nil, fmt.Errorf("marshal columns: %w", err)
	}
	_, err = tctx.Store.ExecContext(ctx,
		`INSERT OR REPLACE INTO hippocampus (table_name, description, columns_json, created_by, agent_owned)
		 VALUES (?, ?, ?, ?, 1)`,
		tableName, args.Description, string(colsJSON), tctx.AgentID)
	if err != nil {
		return nil, fmt.Errorf("register in hippocampus: %w", err)
	}

	return &Result{Output: fmt.Sprintf("Created table %q with %d columns", tableName, len(args.Columns))}, nil
}

// --- QueryTableTool ---

// QueryTableTool lets the agent query its own tables.
type QueryTableTool struct{}

func (t *QueryTableTool) Name() string        { return "query_table" }
func (t *QueryTableTool) Description() string { return "Query rows from an agent-owned table." }
func (t *QueryTableTool) Risk() RiskLevel     { return RiskCaution }
func (t *QueryTableTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"table": {"type": "string", "description": "Table name (without agent prefix)"},
			"query": {"type": "string", "description": "Optional bounded predicate: column OP literal joined by AND; supported operators are =, !=, <, <=, >, >=, LIKE"},
			"limit": {"type": "integer", "description": "Max rows to return (default 50)", "default": 50}
		},
		"required": ["table"]
	}`)
}

func (t *QueryTableTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Table string `json:"table"`
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	args.Limit = 50
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}

	if !validIdentifier.MatchString(args.Table) {
		return nil, fmt.Errorf("table name must be alphanumeric and underscores only")
	}
	if args.Limit <= 0 || args.Limit > 500 {
		args.Limit = 50
	}

	tableName, err := agentTableName(tctx.AgentID, args.Table)
	if err != nil {
		return nil, err
	}

	// Validate table exists in hippocampus registry.
	var exists int
	err = tctx.Store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hippocampus WHERE table_name = ? AND agent_owned = 1`,
		tableName).Scan(&exists)
	if err != nil {
		return nil, fmt.Errorf("check hippocampus: %w", err)
	}
	if exists == 0 {
		available := listRegisteredAgentTables(ctx, tctx.Store, tctx.AgentID)
		if len(available) == 0 {
			return nil, fmt.Errorf("table %q not found in hippocampus registry; available tables: none (no agent-owned tables are registered)", args.Table)
		}
		return nil, fmt.Errorf("table %q not found in hippocampus registry; available tables: %s", args.Table, strings.Join(available, ", "))
	}

	validCols := map[string]bool{
		"id":         true,
		"created_at": true,
	}
	var registeredCols []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	var colsJSON string
	err = tctx.Store.QueryRowContext(ctx,
		`SELECT columns_json FROM hippocampus WHERE table_name = ? AND agent_owned = 1`,
		tableName).Scan(&colsJSON)
	if err != nil {
		return nil, fmt.Errorf("load registered columns: %w", err)
	}
	if err := json.Unmarshal([]byte(colsJSON), &registeredCols); err != nil {
		return nil, fmt.Errorf("parse registered columns: %w", err)
	}
	for _, col := range registeredCols {
		validCols[col.Name] = true
	}

	querySQL := fmt.Sprintf("SELECT * FROM %s", quoteIdentifier(tableName))
	var queryArgs []any
	if strings.TrimSpace(args.Query) != "" {
		whereSQL, whereArgs, err := buildAgentWhereClause(args.Query, validCols)
		if err != nil {
			return nil, fmt.Errorf("invalid query predicate: %w", err)
		}
		querySQL += " WHERE " + whereSQL
		queryArgs = append(queryArgs, whereArgs...)
	}
	querySQL += fmt.Sprintf(" LIMIT %d", args.Limit)

	rows, err := tctx.Store.QueryContext(ctx, querySQL, queryArgs...)
	if err != nil {
		return nil, fmt.Errorf("query table: %w", err)
	}
	defer func() { _ = rows.Close() }()

	columns, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("get columns: %w", err)
	}

	var results []map[string]any
	for rows.Next() {
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("scan row: %w", err)
		}
		row := make(map[string]any)
		for i, col := range columns {
			row[col] = values[i]
		}
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rows: %w", err)
	}

	if len(results) == 0 {
		return &Result{Output: "[]"}, nil
	}

	data, err := json.Marshal(results)
	if err != nil {
		return nil, fmt.Errorf("marshal results: %w", err)
	}
	return &Result{Output: string(data)}, nil
}

// listRegisteredAgentTables returns the short table names registered in hippocampus
// for agentID (stripping the internal "agent_<agentID>_" prefix) so unknown-table
// errors tell the model what tables actually exist (#255).
func listRegisteredAgentTables(ctx context.Context, store db.Querier, agentID string) []string {
	if store == nil {
		return nil
	}
	rows, err := store.QueryContext(ctx,
		`SELECT table_name FROM hippocampus WHERE agent_owned = 1 ORDER BY table_name`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	prefix := ""
	if p, err := agentTableName(agentID, "x"); err == nil && strings.HasSuffix(p, "x") {
		prefix = strings.TrimSuffix(p, "x")
	}
	var out []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) != nil {
			continue
		}
		if prefix != "" && strings.HasPrefix(name, prefix) {
			out = append(out, strings.TrimPrefix(name, prefix))
		} else if prefix == "" {
			out = append(out, name)
		}
	}
	return out
}
