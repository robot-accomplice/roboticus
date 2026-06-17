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
	case "session_messages":
		return "Messages within sessions", "read"
	case "turns":
		return "Conversation turn tracking", "internal"
	case "tool_calls":
		return "Tool invocation log", "read"
	case "policy_decisions":
		return "Policy evaluation results", "internal"
	case "working_memory":
		return "Session-scoped working memory", "read"
	case "episodic_memory":
		return "Long-term event memory", "read"
	case "semantic_memory":
		return "Factual knowledge store", "read"
	case "procedural_memory":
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
	case "approval_requests":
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

	if err := json.Unmarshal([]byte(columnsJSON), &e.Columns); err != nil {
		log.Warn().Err(err).Str("table", e.TableName).Msg("failed to deserialize column definitions")
		e.Columns = nil
	}
	return &e, nil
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
