package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"roboticus/internal/db"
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

// agentTableName builds the fully-qualified agent table name.
func agentTableName(agentID, name string) string {
	return fmt.Sprintf("agent_%s_%s", agentID, name)
}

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

	tableName := agentTableName(tctx.AgentID, args.Name)

	// Build CREATE TABLE statement.
	var colDefs []string
	for _, col := range args.Columns {
		colDefs = append(colDefs, fmt.Sprintf("%s %s", col.Name, strings.ToUpper(col.Type)))
	}
	createSQL := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (id TEXT PRIMARY KEY, created_at TEXT NOT NULL DEFAULT (datetime('now')), %s)",
		tableName, strings.Join(colDefs, ", "))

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

	tableName := agentTableName(tctx.AgentID, args.Table)

	// Validate table exists in hippocampus registry.
	var exists int
	err := tctx.Store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hippocampus WHERE table_name = ? AND agent_owned = 1`,
		tableName).Scan(&exists)
	if err != nil {
		return nil, fmt.Errorf("check hippocampus: %w", err)
	}
	if exists == 0 {
		return nil, fmt.Errorf("table %q not found in hippocampus registry", args.Table)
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

	querySQL := fmt.Sprintf("SELECT * FROM %s", tableName)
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

type predicateTokenKind int

const (
	predicateTokenEOF predicateTokenKind = iota
	predicateTokenIdent
	predicateTokenOp
	predicateTokenString
	predicateTokenNumber
	predicateTokenAnd
	predicateTokenNull
	predicateTokenBool
)

type predicateToken struct {
	kind predicateTokenKind
	text string
}

func buildAgentWhereClause(input string, validCols map[string]bool) (string, []any, error) {
	tokens, err := tokenizePredicate(input)
	if err != nil {
		return "", nil, err
	}
	p := predicateParser{tokens: tokens, validCols: validCols}
	return p.parse()
}

type predicateParser struct {
	tokens    []predicateToken
	pos       int
	validCols map[string]bool
}

func (p *predicateParser) parse() (string, []any, error) {
	var clauses []string
	var args []any
	for {
		clause, arg, err := p.parsePredicate()
		if err != nil {
			return "", nil, err
		}
		clauses = append(clauses, clause)
		args = append(args, arg)

		if p.peek().kind == predicateTokenEOF {
			break
		}
		if p.peek().kind != predicateTokenAnd {
			return "", nil, fmt.Errorf("only AND-conjoined predicates are supported")
		}
		p.next()
		if p.peek().kind == predicateTokenEOF {
			return "", nil, fmt.Errorf("predicate missing after AND")
		}
	}
	return strings.Join(clauses, " AND "), args, nil
}

func (p *predicateParser) parsePredicate() (string, any, error) {
	col := p.next()
	if col.kind != predicateTokenIdent {
		return "", nil, fmt.Errorf("predicate must start with a column name")
	}
	if !validIdentifier.MatchString(col.text) || !p.validCols[col.text] {
		return "", nil, fmt.Errorf("column %q is not registered for this table", col.text)
	}

	op := p.next()
	if op.kind != predicateTokenOp {
		return "", nil, fmt.Errorf("column %q is missing a comparison operator", col.text)
	}

	value := p.next()
	arg, err := predicateValue(value)
	if err != nil {
		return "", nil, err
	}
	if strings.EqualFold(op.text, "LIKE") {
		if value.kind != predicateTokenString {
			return "", nil, fmt.Errorf("LIKE requires a quoted string value")
		}
	}
	return fmt.Sprintf("%s %s ?", quoteIdentifier(col.text), strings.ToUpper(op.text)), arg, nil
}

func (p *predicateParser) peek() predicateToken {
	if p.pos >= len(p.tokens) {
		return predicateToken{kind: predicateTokenEOF}
	}
	return p.tokens[p.pos]
}

func (p *predicateParser) next() predicateToken {
	token := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return token
}

func predicateValue(token predicateToken) (any, error) {
	switch token.kind {
	case predicateTokenString:
		return token.text, nil
	case predicateTokenNumber:
		if strings.Contains(token.text, ".") {
			val, err := strconv.ParseFloat(token.text, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid numeric literal %q", token.text)
			}
			return val, nil
		}
		val, err := strconv.ParseInt(token.text, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid numeric literal %q", token.text)
		}
		return val, nil
	case predicateTokenBool:
		return strings.EqualFold(token.text, "true"), nil
	case predicateTokenNull:
		return nil, nil
	default:
		return nil, fmt.Errorf("comparison value must be a quoted string, number, boolean, or null")
	}
}

func tokenizePredicate(input string) ([]predicateToken, error) {
	var tokens []predicateToken
	for i := 0; i < len(input); {
		ch := input[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		if isPredicateIdentStart(ch) {
			start := i
			i++
			for i < len(input) && isPredicateIdentPart(input[i]) {
				i++
			}
			text := input[start:i]
			switch {
			case strings.EqualFold(text, "AND"):
				tokens = append(tokens, predicateToken{kind: predicateTokenAnd, text: text})
			case strings.EqualFold(text, "LIKE"):
				tokens = append(tokens, predicateToken{kind: predicateTokenOp, text: text})
			case strings.EqualFold(text, "NULL"):
				tokens = append(tokens, predicateToken{kind: predicateTokenNull, text: text})
			case strings.EqualFold(text, "TRUE"), strings.EqualFold(text, "FALSE"):
				tokens = append(tokens, predicateToken{kind: predicateTokenBool, text: text})
			default:
				tokens = append(tokens, predicateToken{kind: predicateTokenIdent, text: text})
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			text, next, err := scanPredicateString(input, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, predicateToken{kind: predicateTokenString, text: text})
			i = next
			continue
		}
		if ch == '-' || (ch >= '0' && ch <= '9') {
			text, next, err := scanPredicateNumber(input, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, predicateToken{kind: predicateTokenNumber, text: text})
			i = next
			continue
		}
		if token, next, ok := scanPredicateOperator(input, i); ok {
			tokens = append(tokens, token)
			i = next
			continue
		}
		return nil, fmt.Errorf("unsupported token near %q", input[i:])
	}
	tokens = append(tokens, predicateToken{kind: predicateTokenEOF})
	return tokens, nil
}

func scanPredicateOperator(input string, pos int) (predicateToken, int, bool) {
	for _, op := range []string{"!=", "<=", ">=", "=", "<", ">"} {
		if strings.HasPrefix(input[pos:], op) {
			return predicateToken{kind: predicateTokenOp, text: op}, pos + len(op), true
		}
	}
	return predicateToken{}, pos, false
}

func scanPredicateString(input string, pos int) (string, int, error) {
	quote := input[pos]
	var b strings.Builder
	for i := pos + 1; i < len(input); i++ {
		ch := input[i]
		if ch == quote {
			if quote == '\'' && i+1 < len(input) && input[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			return b.String(), i + 1, nil
		}
		if ch == '\\' && i+1 < len(input) {
			i++
			b.WriteByte(input[i])
			continue
		}
		b.WriteByte(ch)
	}
	return "", 0, fmt.Errorf("unterminated quoted string")
}

func scanPredicateNumber(input string, pos int) (string, int, error) {
	start := pos
	if input[pos] == '-' {
		pos++
		if pos >= len(input) || input[pos] < '0' || input[pos] > '9' {
			return "", 0, fmt.Errorf("invalid numeric literal near %q", input[start:])
		}
	}
	for pos < len(input) && input[pos] >= '0' && input[pos] <= '9' {
		pos++
	}
	if pos < len(input) && input[pos] == '.' {
		pos++
		if pos >= len(input) || input[pos] < '0' || input[pos] > '9' {
			return "", 0, fmt.Errorf("invalid numeric literal near %q", input[start:])
		}
		for pos < len(input) && input[pos] >= '0' && input[pos] <= '9' {
			pos++
		}
	}
	return input[start:pos], pos, nil
}

func isPredicateIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isPredicateIdentPart(ch byte) bool {
	return isPredicateIdentStart(ch) || (ch >= '0' && ch <= '9')
}

// --- InsertRowTool ---

// InsertRowTool lets the agent insert rows into its own tables.
type InsertRowTool struct{}

func (t *InsertRowTool) Name() string        { return "insert_row" }
func (t *InsertRowTool) Description() string { return "Insert a row into an agent-owned table." }
func (t *InsertRowTool) Risk() RiskLevel     { return RiskCaution }
func (t *InsertRowTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"table": {"type": "string", "description": "Table name (without agent prefix)"},
			"data":  {"type": "object", "description": "Column name to value mapping"}
		},
		"required": ["table", "data"]
	}`)
}

func (t *InsertRowTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Table string         `json:"table"`
		Data  map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}

	if !validIdentifier.MatchString(args.Table) {
		return nil, fmt.Errorf("table name must be alphanumeric and underscores only")
	}
	if len(args.Data) == 0 {
		return nil, fmt.Errorf("data must contain at least one column")
	}

	tableName := agentTableName(tctx.AgentID, args.Table)

	// Validate table exists and get registered columns.
	var colsJSON string
	err := tctx.Store.QueryRowContext(ctx,
		`SELECT columns_json FROM hippocampus WHERE table_name = ? AND agent_owned = 1`,
		tableName).Scan(&colsJSON)
	if err != nil {
		return nil, fmt.Errorf("table %q not found in hippocampus registry", args.Table)
	}

	var registeredCols []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(colsJSON), &registeredCols); err != nil {
		return nil, fmt.Errorf("parse registered columns: %w", err)
	}

	validCols := make(map[string]bool)
	for _, c := range registeredCols {
		validCols[c.Name] = true
	}

	// Validate all provided column names.
	for col := range args.Data {
		if !validIdentifier.MatchString(col) {
			return nil, fmt.Errorf("column name %q must be alphanumeric and underscores only", col)
		}
		if !validCols[col] {
			return nil, fmt.Errorf("column %q is not registered for table %q", col, args.Table)
		}
	}

	// Build INSERT statement with auto-generated id.
	id := db.NewID()
	colNames := []string{"id"}
	placeholders := []string{"?"}
	values := []any{id}

	for col, val := range args.Data {
		colNames = append(colNames, col)
		placeholders = append(placeholders, "?")
		values = append(values, val)
	}

	insertSQL := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		tableName,
		strings.Join(colNames, ", "),
		strings.Join(placeholders, ", "))

	if _, err := tctx.Store.ExecContext(ctx, insertSQL, values...); err != nil {
		return nil, fmt.Errorf("insert row: %w", err)
	}

	return &Result{Output: fmt.Sprintf("Inserted row (id=%s) into %s", id, tableName)}, nil
}

// --- AlterTableTool ---

// AlterTableTool lets the agent add or drop columns on its own tables.
type AlterTableTool struct{}

func (t *AlterTableTool) Name() string        { return "alter_table" }
func (t *AlterTableTool) Description() string { return "Add or drop a column on an agent-owned table." }
func (t *AlterTableTool) Risk() RiskLevel     { return RiskCaution }
func (t *AlterTableTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"table_name": {"type": "string", "description": "Table name (without agent prefix)"},
			"operation": {"type": "string", "enum": ["add_column", "drop_column"], "description": "Operation to perform"},
			"column": {
				"type": "object",
				"properties": {
					"name":        {"type": "string", "description": "Column name"},
					"type":        {"type": "string", "enum": ["TEXT", "INTEGER", "REAL", "BLOB"], "description": "Column type (required for add_column)"},
					"nullable":    {"type": "boolean", "description": "Whether column is nullable", "default": true},
					"description": {"type": "string", "description": "Column description"}
				},
				"required": ["name"]
			}
		},
		"required": ["table_name", "operation", "column"]
	}`)
}

func (t *AlterTableTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		TableName string `json:"table_name"`
		Operation string `json:"operation"`
		Column    struct {
			Name        string `json:"name"`
			Type        string `json:"type"`
			Nullable    *bool  `json:"nullable"`
			Description string `json:"description"`
		} `json:"column"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}

	if !validIdentifier.MatchString(args.TableName) {
		return nil, fmt.Errorf("table name must be alphanumeric and underscores only")
	}
	if !validIdentifier.MatchString(args.Column.Name) {
		return nil, fmt.Errorf("column name must be alphanumeric and underscores only")
	}

	tableName := agentTableName(tctx.AgentID, args.TableName)

	// Validate table exists in hippocampus.
	var colsJSON string
	err := tctx.Store.QueryRowContext(ctx,
		`SELECT columns_json FROM hippocampus WHERE table_name = ? AND agent_owned = 1`,
		tableName).Scan(&colsJSON)
	if err != nil {
		return nil, fmt.Errorf("table %q not found in hippocampus registry", args.TableName)
	}

	var registeredCols []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(colsJSON), &registeredCols); err != nil {
		return nil, fmt.Errorf("parse registered columns: %w", err)
	}

	switch args.Operation {
	case "add_column":
		colType := strings.ToUpper(args.Column.Type)
		if !allowedColumnTypes[colType] {
			return nil, fmt.Errorf("column type %q not allowed; use TEXT, INTEGER, REAL, or BLOB", args.Column.Type)
		}
		// Check column count limit.
		if len(registeredCols)+1 > maxColumns {
			return nil, fmt.Errorf("maximum %d columns allowed", maxColumns)
		}
		// Check for duplicate.
		for _, c := range registeredCols {
			if c.Name == args.Column.Name {
				return nil, fmt.Errorf("column %q already exists", args.Column.Name)
			}
		}

		alterSQL := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", tableName, args.Column.Name, colType)
		if _, err := tctx.Store.ExecContext(ctx, alterSQL); err != nil {
			return nil, fmt.Errorf("alter table: %w", err)
		}

		// Update hippocampus registry.
		registeredCols = append(registeredCols, struct {
			Name string `json:"name"`
			Type string `json:"type"`
		}{Name: args.Column.Name, Type: colType})

	case "drop_column":
		// Verify column exists.
		found := false
		var newCols []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		}
		for _, c := range registeredCols {
			if c.Name == args.Column.Name {
				found = true
			} else {
				newCols = append(newCols, c)
			}
		}
		if !found {
			return nil, fmt.Errorf("column %q not found in table %q", args.Column.Name, args.TableName)
		}

		alterSQL := fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", tableName, args.Column.Name)
		if _, err := tctx.Store.ExecContext(ctx, alterSQL); err != nil {
			return nil, fmt.Errorf("alter table: %w", err)
		}
		registeredCols = newCols

	default:
		return nil, fmt.Errorf("operation must be add_column or drop_column")
	}

	// Persist updated columns to hippocampus.
	updatedJSON, err := json.Marshal(registeredCols)
	if err != nil {
		return nil, fmt.Errorf("marshal columns: %w", err)
	}
	_, err = tctx.Store.ExecContext(ctx,
		`UPDATE hippocampus SET columns_json = ? WHERE table_name = ?`,
		string(updatedJSON), tableName)
	if err != nil {
		return nil, fmt.Errorf("update hippocampus: %w", err)
	}

	return &Result{Output: fmt.Sprintf("Altered table %q: %s column %q", tableName, args.Operation, args.Column.Name)}, nil
}

// --- DropTableTool ---

// DropTableTool lets the agent drop its own tables.
type DropTableTool struct{}

func (t *DropTableTool) Name() string        { return "drop_table" }
func (t *DropTableTool) Description() string { return "Drop an agent-owned table." }
func (t *DropTableTool) Risk() RiskLevel     { return RiskCaution }
func (t *DropTableTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"table_name": {"type": "string", "description": "Table name (without agent prefix)"}
		},
		"required": ["table_name"]
	}`)
}

func (t *DropTableTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		TableName string `json:"table_name"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}

	if !validIdentifier.MatchString(args.TableName) {
		return nil, fmt.Errorf("table name must be alphanumeric and underscores only")
	}

	tableName := agentTableName(tctx.AgentID, args.TableName)

	// Validate table exists in hippocampus.
	var exists int
	err := tctx.Store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM hippocampus WHERE table_name = ? AND agent_owned = 1`,
		tableName).Scan(&exists)
	if err != nil || exists == 0 {
		return nil, fmt.Errorf("table %q not found in hippocampus registry", args.TableName)
	}

	// Drop the table.
	dropSQL := fmt.Sprintf("DROP TABLE IF EXISTS %s", tableName)
	if _, err := tctx.Store.ExecContext(ctx, dropSQL); err != nil {
		return nil, fmt.Errorf("drop table: %w", err)
	}

	// Remove from hippocampus.
	_, err = tctx.Store.ExecContext(ctx,
		`DELETE FROM hippocampus WHERE table_name = ?`, tableName)
	if err != nil {
		return nil, fmt.Errorf("remove from hippocampus: %w", err)
	}

	return &Result{Output: fmt.Sprintf("Dropped table %q", tableName)}, nil
}
