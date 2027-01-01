// Hippocampus advanced operations — agent-owned table management,
// schema introspection, and context summaries.
//
//
// The basic HippocampusRegistry lives in repository.go; this file adds:
// - GetTable, ListAgentTables
// - CreateAgentTable, DropAgentTable (with SQL identifier validation)
// - SchemaSummary, CompactSummary (context injection)
// - BootstrapHippocampus (auto-discovery + consistency check)

package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"roboticus/internal/textutil"
	"strings"

	"github.com/rs/zerolog/log"
)

// ColumnDef describes a column within a hippocampus schema entry.
type ColumnDef struct {
	Name        string `json:"name"`
	ColType     string `json:"col_type"`
	Nullable    bool   `json:"nullable"`
	Description string `json:"description,omitempty"`
}

// SchemaEntry is a fully hydrated hippocampus row with parsed columns.
type SchemaEntry struct {
	TableName   string
	Description string
	Columns     []ColumnDef
	CreatedBy   string
	AgentOwned  bool
	CreatedAt   string
	UpdatedAt   string
	AccessLevel string
	RowCount    int64
}

// GetTable looks up a single table's schema entry.
func (h *HippocampusRegistry) GetTable(ctx context.Context, tableName string) (*SchemaEntry, error) {
	row := h.q.QueryRowContext(ctx,
		`SELECT table_name, description, columns_json, created_by, agent_owned,
		        created_at, updated_at, access_level, row_count
		 FROM hippocampus WHERE table_name = ?`, tableName)
	return scanSchemaEntry(row)
}

// ListAllTables returns all registered schema entries (fully hydrated).
func (h *HippocampusRegistry) ListAllTables(ctx context.Context) ([]SchemaEntry, error) {
	rows, err := h.q.QueryContext(ctx,
		`SELECT table_name, description, columns_json, created_by, agent_owned,
		        created_at, updated_at, access_level, row_count
		 FROM hippocampus ORDER BY table_name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return collectSchemaEntries(rows)
}

// CompactSummary generates a concise hippocampus summary for context injection (~200 tokens).
// Prioritizes agent-owned tables (fully listed), then knowledge sources, then system table names.
func (h *HippocampusRegistry) CompactSummary(ctx context.Context) (string, error) {
	tables, err := h.ListAllTables(ctx)
	if err != nil {
		return "", err
	}
	if len(tables) == 0 {
		return "", nil
	}

	var systemNames []string
	var agentLines []string
	var knowledgeLines []string

	for _, entry := range tables {
		if entry.AgentOwned {
			displayName := ShortAgentTableName(entry.TableName, entry.CreatedBy)
			agentLines = append(agentLines,
				fmt.Sprintf("- %s (%d rows): %s", displayName, entry.RowCount, entry.Description))
		} else if strings.HasPrefix(entry.TableName, "knowledge:") {
			knowledgeLines = append(knowledgeLines,
				fmt.Sprintf("- %s (%d chunks): %s", entry.TableName, entry.RowCount, entry.Description))
		} else {
			systemNames = append(systemNames, entry.TableName)
		}
	}

	if len(agentLines) == 0 && len(knowledgeLines) == 0 {
		return "", nil
	}

	var sb strings.Builder
	sb.WriteString("[Database]\n")

	if len(agentLines) > 0 {
		sb.WriteString("Your tables:\n")
		for _, line := range agentLines {
			sb.WriteString(line + "\n")
		}
	}
	if len(knowledgeLines) > 0 {
		sb.WriteString("Knowledge sources:\n")
		for _, line := range knowledgeLines {
			sb.WriteString(line + "\n")
		}
	}
	if len(systemNames) > 0 {
		fmt.Fprintf(&sb, "System tables (%d): %s\n",
			len(systemNames), strings.Join(systemNames, ", "))
	}

	sb.WriteString("Use create_table/alter_table/drop_table tools to manage your tables. ")
	sb.WriteString("Use get_runtime_context for full schema details.")

	result := sb.String()
	if len(result) > 1000 {
		result = textutil.TruncateBytes(result, 1000)
		if idx := strings.LastIndex(result, "\n"); idx > 0 {
			result = result[:idx]
		}
		result += "\n...(use introspection tools for details)\n"
	}
	return result, nil
}

// RegisterTableFull registers a table with all hippocampus fields (Rust parity).
func (h *HippocampusRegistry) RegisterTableFull(
	ctx context.Context,
	tableName, description string,
	columns []ColumnDef,
	createdBy string,
	agentOwned bool,
	accessLevel string,
	rowCount int64,
) error {
	columnsJSON, _ := json.Marshal(columns)
	_, err := h.q.ExecContext(ctx,
		`INSERT OR REPLACE INTO hippocampus
		 (table_name, description, columns_json, created_by, agent_owned, access_level, row_count, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, datetime('now'))`,
		tableName, description, string(columnsJSON), createdBy, boolToInt(agentOwned), accessLevel, rowCount)
	return err
}

// BootstrapHippocampus auto-discovers all tables, introspects columns,
// and registers them. Also removes stale entries for dropped tables.
func (h *HippocampusRegistry) BootstrapHippocampus(ctx context.Context) error {
	// Phase 1: Discover all tables.
	rows, err := h.q.QueryContext(ctx,
		`SELECT name FROM sqlite_master
		 WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		 ORDER BY name`)
	if err != nil {
		return err
	}

	type tableData struct {
		name    string
		columns []ColumnDef
		count   int64
	}
	var discovered []tableData

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		names = append(names, name)
	}
	_ = rows.Close()

	// Introspect each table.
	for _, name := range names {
		columns := h.introspectColumns(ctx, name)
		var count int64
		_ = h.q.QueryRowContext(ctx,
			fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, name)).Scan(&count)
		discovered = append(discovered, tableData{name: name, columns: columns, count: count})
	}

	// Phase 2: Register each table.
	for _, td := range discovered {
		desc, accessLevel := systemTableMetadata(td.name)

		// Preserve existing agent-owned entries.
		existing, _ := h.GetTable(ctx, td.name)
		if existing != nil && existing.AgentOwned {
			if err := h.RegisterTableFull(ctx, td.name, existing.Description, td.columns,
				existing.CreatedBy, true, existing.AccessLevel, td.count); err != nil {
				return err
			}
			continue
		}

		if err := h.RegisterTableFull(ctx, td.name, desc, td.columns,
			"system", false, accessLevel, td.count); err != nil {
			return err
		}
	}

	// Phase 3: Consistency check — remove stale entries.
	existingSet := make(map[string]bool, len(discovered))
	for _, td := range discovered {
		existingSet[td.name] = true
	}

	registered, err := h.ListAllTables(ctx)
	if err != nil {
		return err
	}
	for _, entry := range registered {
		if !existingSet[entry.TableName] {
			log.Warn().Str("table", entry.TableName).Msg("hippocampus entry for missing table, removing")
			_, _ = h.q.ExecContext(ctx,
				`DELETE FROM hippocampus WHERE table_name = ?`, entry.TableName)
		}
	}

	log.Info().Int("tables", len(discovered)).Msg("hippocampus bootstrapped with schema map")
	return nil
}

// introspectColumns reads column definitions via PRAGMA table_info.
func (h *HippocampusRegistry) introspectColumns(ctx context.Context, tableName string) []ColumnDef {
	rows, err := h.q.QueryContext(ctx,
		fmt.Sprintf(`PRAGMA table_info("%s")`, tableName))
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	var cols []ColumnDef
	for rows.Next() {
		var cid int
		var name, colType string
		var notnull int
		var dfltValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notnull, &dfltValue, &pk); err != nil {
			continue
		}
		cols = append(cols, ColumnDef{
			Name:     name,
			ColType:  colType,
			Nullable: notnull == 0,
		})
	}
	return cols
}
