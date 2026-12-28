package db

import (
	"context"
	"strings"
	"time"
)

// SiblingTurnSummary describes a concurrent or recently completed turn in
// another session belonging to the same agent and operator scope.
type SiblingTurnSummary struct {
	SessionID    string
	Channel      string
	Status       string
	TopicPreview string
	CreatedAtMS  int64
}

// RecentSiblingActivity returns up to limit in-flight ('running') or recently
// completed turns from sibling sessions sharing the same agent and scope_key
// (skipping internal/non-interactive/benchmark sessions). Returns nil when
// windowMinutes <= 0 or no sibling activity exists, so idle turns pay 0 tokens.
func (s *Store) RecentSiblingActivity(ctx context.Context, agentID, excludeSessionID string, windowMinutes, limit int) ([]SiblingTurnSummary, error) {
	if s == nil || strings.TrimSpace(excludeSessionID) == "" || windowMinutes <= 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 3
	}
	var currentScope string
	if err := s.QueryRowContext(ctx, `SELECT COALESCE(scope_key, '') FROM sessions WHERE id = ?`, excludeSessionID).Scan(&currentScope); err != nil {
		return nil, nil
	}
	currentScope = strings.TrimSpace(currentScope)
	if currentScope == "" {
		return nil, nil
	}
	cutoffMS := time.Now().Add(-time.Duration(windowMinutes) * time.Minute).UnixMilli()
	rows, err := s.QueryContext(ctx, `
		SELECT t.session_id,
		       COALESCE(NULLIF(t.channel, ''), s.scope_key) AS ch,
		       t.status,
		       COALESCE(t.input_content, ''),
		       COALESCE(t.created_at, 0)
		  FROM turns t
		  JOIN sessions s ON s.id = t.session_id
		 WHERE s.agent_id = ?
		   AND t.session_id != ?
		   AND s.scope_key = ?
		   AND COALESCE(s.non_interactive, 0) = 0`+nonBenchmarkScopeSQL("s")+`
		   AND s.scope_key NOT LIKE 'agency:%'
		   AND s.scope_key NOT LIKE 'cron:%'
		   AND s.scope_key NOT LIKE 'heartbeat:%'
		   AND s.scope_key NOT LIKE 'subagent:%'
		   AND s.scope_key NOT LIKE 'mechanic:%'
		   AND s.scope_key NOT LIKE 'system:%'
		   AND (t.status = 'running' OR (t.status = 'completed' AND t.created_at >= ?))
		 ORDER BY CASE WHEN t.status = 'running' THEN 0 ELSE 1 END, t.created_at DESC
		 LIMIT ?`,
		agentID, excludeSessionID, currentScope, cutoffMS, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []SiblingTurnSummary
	for rows.Next() {
		var item SiblingTurnSummary
		if err := rows.Scan(&item.SessionID, &item.Channel, &item.Status, &item.TopicPreview, &item.CreatedAtMS); err != nil {
			return nil, err
		}
		item.TopicPreview = cleanSiblingPreview(item.TopicPreview, 120)
		out = append(out, item)
	}
	return out, rows.Err()
}

func cleanSiblingPreview(raw string, maxRunes int) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "..."
}
