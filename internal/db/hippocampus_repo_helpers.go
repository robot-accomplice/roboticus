// Code organization: part of package db, split from hippocampus_repo.go (~500-line cap).
//
// Standalone helpers for hippocampus schema management: SQL identifier
// validation, system-table metadata, and SchemaEntry row scanning.
package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"
)

// validateSQLIdentifier ensures a string is safe as a SQL identifier.
func validateSQLIdentifier(s string) error {
	if s == "" {
		return fmt.Errorf("invalid SQL identifier: empty string")
	}
	if s[0] >= '0' && s[0] <= '9' {
		return fmt.Errorf("invalid SQL identifier: %s (starts with digit)", s)
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return fmt.Errorf("invalid SQL identifier: %s", s)
		}
	}
	return nil
}

// systemTableMetadata returns (description, access_level) for known system tables.
func systemTableMetadata(tableName string) (string, string) {
	switch tableName {
	case "schema_version":
		return "Schema migration version tracking", "internal"
	case "sessions":
		return "User conversation sessions", "read"
	case tableSessionMessages:
		return "Messages within sessions", "read"
	case "turns":
		return "Conversation turn tracking", "internal"
	case "tool_calls":
		return "Tool invocation log", "read"
	case "policy_decisions":
		return "Policy evaluation results", "internal"
	case "working_memory":
		return "Session-scoped working memory", "read"
	case tableEpisodicMemory:
		return "Long-term event memory", "read"
	case tableSemanticMemory:
		return "Factual knowledge store", "read"
	case tableProceduralMemory:
		return "Learned procedure memory", "read"
	case "relationship_memory":
		return "Entity relationship memory", "read"
	case "tasks":
		return "Task queue for agent work items", "read"
	case "cron_jobs":
		return "Scheduled cron jobs", "read"
	case "cron_runs":
		return "Cron job execution history", "read"
	case "transactions":
		return "Wallet transaction log", "internal"
	case "inference_costs":
		return "LLM inference cost tracking", "internal"
	case "identity":
		return "Agent identity and credentials", "internal"
	case "os_personality_history":
		return "OS personality evolution log", "internal"
	case "metric_snapshots":
		return "System metric snapshots", "internal"
	case "discovered_agents":
		return "Discovered peer agents", "read"
	case "skills":
		return "Registered agent skills", "read"
	case "delivery_queue":
		return "Durable message delivery queue", "internal"
	case tableApprovalRequests:
		return "Pending human approval requests", "read"
	case "plugins":
		return "Installed plugins", "read"
	case "embeddings":
		return "Vector embeddings store", "internal"
	case "sub_agents":
		return "Spawned sub-agent registry", "read"
	case "context_checkpoints":
		return "Context checkpoint snapshots", "internal"
	case "hippocampus":
		return "Schema map (this table)", "internal"
	case "learned_skills":
		return "Skills synthesized from successful tool sequences", "read"
	default:
		return "Agent-managed table", "readwrite"
	}
}

// scanSchemaEntry scans a single row into a SchemaEntry.
func scanSchemaEntry(row *sql.Row) (*SchemaEntry, error) {
	var e SchemaEntry
	var columnsJSON string
	var agentOwned int
	var accessLevel sql.NullString
	var rowCount sql.NullInt64

	err := row.Scan(&e.TableName, &e.Description, &columnsJSON, &e.CreatedBy,
		&agentOwned, &e.CreatedAt, &e.UpdatedAt, &accessLevel, &rowCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	e.AgentOwned = agentOwned != 0
	e.AccessLevel = "internal"
	if accessLevel.Valid {
		e.AccessLevel = accessLevel.String
	}
	if rowCount.Valid {
		e.RowCount = rowCount.Int64
	}

	cols, err := parseColumnDefs(columnsJSON)
	if err != nil {
		log.Warn().Err(err).Str("table", e.TableName).Msg("failed to deserialize column definitions")
	}
	e.Columns = cols
	return &e, nil
}

// parseColumnDefs tolerates BOTH formats that get written to hippocampus
// columns_json: the authoritative []ColumnDef object form (RegisterTableFull
// derives it from the live DB schema) AND the legacy bare []string column-name form
// (the startup core-schema seed in repository.go writes raw name arrays). The two
// producers alternate every boot (seed clobbers []string -> sync rewrites
// []ColumnDef -> next boot re-clobbers), so a reader that only accepts the object
// form logged ~13 false "failed to deserialize" WRN per startup and nil'd those
// tables' schema in the transient window between seed and sync. Coercing a
// string-array to ColumnDef{Name} makes both forms parse cleanly.
func parseColumnDefs(columnsJSON string) ([]ColumnDef, error) {
	if strings.TrimSpace(columnsJSON) == "" {
		return nil, nil
	}
	var defs []ColumnDef
	objErr := json.Unmarshal([]byte(columnsJSON), &defs)
	if objErr == nil {
		return defs, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(columnsJSON), &names); err == nil {
		defs = make([]ColumnDef, len(names))
		for i, n := range names {
			defs[i] = ColumnDef{Name: n}
		}
		return defs, nil
	}
	// Neither form parsed — surface the authoritative object-form error.
	return nil, objErr
}

// collectSchemaEntries collects rows into SchemaEntry slice.
func collectSchemaEntries(rows *sql.Rows) ([]SchemaEntry, error) {
	var entries []SchemaEntry
	for rows.Next() {
		var e SchemaEntry
		var columnsJSON string
		var agentOwned int
		var accessLevel sql.NullString
		var rowCount sql.NullInt64

		if err := rows.Scan(&e.TableName, &e.Description, &columnsJSON, &e.CreatedBy,
			&agentOwned, &e.CreatedAt, &e.UpdatedAt, &accessLevel, &rowCount); err != nil {
			continue
		}

		e.AgentOwned = agentOwned != 0
		e.AccessLevel = "internal"
		if accessLevel.Valid {
			e.AccessLevel = accessLevel.String
		}
		if rowCount.Valid {
			e.RowCount = rowCount.Int64
		}

		if err := json.Unmarshal([]byte(columnsJSON), &e.Columns); err != nil {
			e.Columns = nil
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}
