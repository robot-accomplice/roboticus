package db

import (
	"context"
	"strings"
)

// ListAgentOwnedTables returns the table names registered in hippocampus with
// agent_owned = 1, sorted alphabetically.
func ListAgentOwnedTables(ctx context.Context, q Querier) []string {
	if q == nil {
		return nil
	}
	rows, err := q.QueryContext(ctx,
		`SELECT table_name FROM hippocampus WHERE agent_owned = 1 ORDER BY table_name`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			out = append(out, name)
		}
	}
	return out
}

// ListSessionToolCallIDs returns up to limit distinct tool_call_ids recorded
// for sessionID, newest first.
func ListSessionToolCallIDs(ctx context.Context, store *Store, sessionID string, limit int) []string {
	if store == nil || strings.TrimSpace(sessionID) == "" || limit <= 0 {
		return nil
	}
	rows, err := store.QueryContext(ctx,
		`SELECT id, turn_id
		   FROM tool_calls
		  WHERE turn_id IN (SELECT id FROM turns WHERE session_id = ?)
		  ORDER BY rowid DESC
		  LIMIT ?`, sessionID, limit)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[string]struct{}, limit)
	var ids []string
	for rows.Next() {
		var fullID, turnID string
		if err := rows.Scan(&fullID, &turnID); err != nil {
			continue
		}
		callID := strings.TrimPrefix(fullID, turnID+":")
		if callID == "" {
			continue
		}
		if _, dup := seen[callID]; dup {
			continue
		}
		seen[callID] = struct{}{}
		ids = append(ids, callID)
	}
	return ids
}

// MemoryOriginRow holds the session, scope_key, and latest turn_id resolved for
// a recalled memory row.
type MemoryOriginRow struct {
	SessionID string
	TurnID    string
	ScopeKey  string
}

// LookupMemoryOrigins resolves origin session/turn/scope metadata for a batch
// of memory row IDs from one memory table.
func LookupMemoryOrigins(ctx context.Context, store *Store, table string, ids []string) map[string]MemoryOriginRow {
	if store == nil || len(ids) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	var query string
	switch table {
	case "episodic_memory", "episodic":
		query = `SELECT l.episodic_id, l.session_id, COALESCE(s.scope_key, ''),
		                COALESCE((SELECT t.id FROM turns t WHERE t.session_id = l.session_id ORDER BY t.created_at DESC, t.rowid DESC LIMIT 1), '')
		           FROM episode_summary_log l
		           LEFT JOIN sessions s ON s.id = l.session_id
		          WHERE l.episodic_id IN (` + placeholders + `)`
	case "semantic_memory", "semantic":
		query = `SELECT kf.semantic_id, m.session_id, COALESCE(s.scope_key, ''),
		                COALESCE((SELECT t.id FROM turns t WHERE t.session_id = m.session_id ORDER BY t.created_at DESC, t.rowid DESC LIMIT 1), '')
		           FROM knowledge_facts kf
		           JOIN session_messages m ON m.id = kf.source_id
		           LEFT JOIN sessions s ON s.id = m.session_id
		          WHERE kf.semantic_id IN (` + placeholders + `)`
	case "knowledge_facts":
		query = `SELECT kf.id, m.session_id, COALESCE(s.scope_key, ''),
		                COALESCE((SELECT t.id FROM turns t WHERE t.session_id = m.session_id ORDER BY t.created_at DESC, t.rowid DESC LIMIT 1), '')
		           FROM knowledge_facts kf
		           JOIN session_messages m ON m.id = kf.source_id
		           LEFT JOIN sessions s ON s.id = m.session_id
		          WHERE kf.id IN (` + placeholders + `)`
	case "working_memory":
		query = `SELECT w.id, COALESCE(w.session_id, ''), COALESCE(s.scope_key, ''),
		                COALESCE((SELECT t.id FROM turns t WHERE t.session_id = w.session_id ORDER BY t.created_at DESC, t.rowid DESC LIMIT 1), '')
		           FROM working_memory w
		           LEFT JOIN sessions s ON s.id = w.session_id
		          WHERE w.id IN (` + placeholders + `)`
	default:
		return nil
	}
	rows, err := store.QueryContext(ctx, query, args...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]MemoryOriginRow, len(ids))
	for rows.Next() {
		var id string
		var orig MemoryOriginRow
		if rows.Scan(&id, &orig.SessionID, &orig.ScopeKey, &orig.TurnID) == nil {
			out[id] = orig
		}
	}
	return out
}
