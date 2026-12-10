package db

import "context"

// ContextMessageRow is one persisted conversation message projected for a context
// rebuild. It is the SINGLE authoritative projection used by BOTH the runtime session
// reload (pipeline loadSession) AND the compaction digest producer, so the two can
// never drift — a drift between "what the producer indexed" and "what the consumer
// reloads" is exactly what made the digest silently discard itself (Finding 1).
type ContextMessageRow struct {
	Role             string
	Content          string
	ContentPartsJSON string
	TopicTag         string
	CreatedAtMs      int64 // epoch milliseconds; 0 when the row has no time
}

// LoadRecentContextMessages returns the most recent persisted messages for a session
// (the last 50, oldest-first) — the same rows the runtime rebuilds a session from.
// Only user/assistant/system rows exist in session_messages (tool results and
// intermediate ReAct/empty-content assistant turns are never persisted), so this is
// already the tool-free, final-answer-only base the consumer sees.
func (s *Store) LoadRecentContextMessages(ctx context.Context, sessionID string) ([]ContextMessageRow, error) {
	rows, err := s.QueryContext(ctx,
		`SELECT role, content, COALESCE(content_parts_json, ''), COALESCE(topic_tag, ''), CASE WHEN typeof(created_at) = 'integer' THEN created_at ELSE 0 END
		   FROM (
		     SELECT rowid, role, content, content_parts_json, created_at, topic_tag
		       FROM session_messages
		      WHERE session_id = ?
		      ORDER BY created_at DESC, rowid DESC
		      LIMIT 50
		   )
		  ORDER BY created_at ASC, rowid ASC`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ContextMessageRow
	for rows.Next() {
		var r ContextMessageRow
		if err := rows.Scan(&r.Role, &r.Content, &r.ContentPartsJSON, &r.TopicTag, &r.CreatedAtMs); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
