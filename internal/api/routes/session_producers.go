package routes

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

const (
	defaultSessionListLimit    = 100
	defaultSessionMessageLimit = 200
)

// BuildSessionsPayload returns the canonical session-list read model used by
// both external REST routes and first-party WebSocket topics.
func BuildSessionsPayload(ctx context.Context, store *db.Store, opts SessionListOptions) (map[string]any, error) {
	if store == nil {
		return nil, fmt.Errorf("session store is unavailable")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultSessionListLimit
	}
	rq := db.NewRouteQueries(store)
	var (
		rows *sql.Rows
		err  error
	)
	if opts.HasFlightRecords {
		rows, err = rq.ListSessionsWithFlightRecords(ctx, limit)
	} else {
		rows, err = rq.ListSessions(ctx, limit)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	sessions := make([]map[string]any, 0)
	for rows.Next() {
		var id, agentID, scopeKey, status, preview string
		var nickname *string
		// sessions.created_at, sessions.updated_at and the derived last_activity_at are INTEGER
		// epoch ms since migration 199. They are rendered as RFC3339 so a client reads a time,
		// not storage digits.
		var createdAt, updatedAt, lastActivityAt int64
		var turnCount, messageCount, traceCount, snapshotCount, totalTokens int64
		var totalCost float64
		if err := rows.Scan(
			&id,
			&agentID,
			&scopeKey,
			&status,
			&nickname,
			&createdAt,
			&updatedAt,
			&turnCount,
			&messageCount,
			&traceCount,
			&snapshotCount,
			&totalTokens,
			&totalCost,
			&lastActivityAt,
			&preview,
		); err != nil {
			return nil, fmt.Errorf("failed to read session row: %w", err)
		}
		session := map[string]any{
			"id":               id,
			"agent_id":         agentID,
			"scope":            scopeKey,
			"status":           status,
			"created_at":       db.EpochMsText(&createdAt),
			"updated_at":       db.EpochMsText(&updatedAt),
			"turn_count":       turnCount,
			"message_count":    messageCount,
			"trace_count":      traceCount,
			"snapshot_count":   snapshotCount,
			"total_tokens":     totalTokens,
			"total_cost":       totalCost,
			"last_activity_at": db.EpochMsText(&lastActivityAt),
		}
		if nickname != nil {
			session["nickname"] = *nickname
		}
		if preview != "" {
			session["preview"] = preview
		}
		sessions = append(sessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"sessions": sessions}, nil
}

// SessionListOptions configures the canonical session-list read model.
type SessionListOptions struct {
	HasFlightRecords bool
	Limit            int
}

// BuildSessionDetailPayload returns one session's chat detail read model.
func BuildSessionDetailPayload(ctx context.Context, store *db.Store, sessionID string) (map[string]any, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("session_id is required")
	}
	if store == nil {
		return nil, fmt.Errorf("session store is unavailable")
	}
	rq := db.NewRouteQueries(store)
	session, err := buildSessionPayload(ctx, rq, sessionID)
	if err != nil {
		return nil, err
	}
	messages, messageMs, err := buildSessionMessagesPayload(ctx, rq, sessionID)
	if err != nil {
		return nil, err
	}
	turns, turnMs, err := buildSessionTurnsPayload(ctx, rq, sessionID)
	if err != nil {
		return nil, err
	}
	pairRepliesWithTurns(messages, messageMs, turns, turnMs)
	feedback, err := buildSessionFeedbackPayload(ctx, rq, sessionID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"session":  session,
		"messages": messages,
		"turns":    turns,
		"feedback": feedback,
	}, nil
}

func buildSessionPayload(ctx context.Context, rq *db.RouteQueries, sessionID string) (map[string]any, error) {
	row := rq.GetSession(ctx, sessionID)
	var id, agentID, scopeKey, status string
	var nickname *string
	var createdAt, updatedAt int64
	if err := row.Scan(&id, &agentID, &scopeKey, &status, &nickname, &createdAt, &updatedAt); err != nil {
		return nil, fmt.Errorf("session not found")
	}
	session := map[string]any{
		"id":         id,
		"agent_id":   agentID,
		"scope":      scopeKey,
		"status":     status,
		"created_at": db.EpochMsText(&createdAt),
		"updated_at": db.EpochMsText(&updatedAt),
	}
	if nickname != nil {
		session["nickname"] = *nickname
	}
	return session, nil
}

// pairRepliesWithTurns sets "turn_id" on each assistant message: the latest turn opened at or
// before the reply. No column links a reply to its turn (a turn opens with the user message;
// the reply is stored later), and the dashboard used to pair them by position, so one turn
// that produced no reply moved every later rating onto the wrong turn. Both lists are in
// created_at order.
func pairRepliesWithTurns(messages []map[string]string, messageMs []int64, turns []map[string]any, turnMs []int64) {
	t := -1
	for i, m := range messages {
		for t+1 < len(turns) && turnMs[t+1] <= messageMs[i] {
			t++
		}
		if m["role"] == "assistant" && t >= 0 {
			if id, ok := turns[t]["id"].(string); ok {
				m["turn_id"] = id
			}
		}
	}
}

func buildSessionMessagesPayload(ctx context.Context, rq *db.RouteQueries, sessionID string) ([]map[string]string, []int64, error) {
	rows, err := rq.SessionMessages(ctx, sessionID, defaultSessionMessageLimit)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	messages := make([]map[string]string, 0)
	var createdMs []int64
	for rows.Next() {
		var id, role, content string
		var createdAt int64
		if err := rows.Scan(&id, &role, &content, &createdAt); err != nil {
			return nil, nil, fmt.Errorf("failed to read session message row: %w", err)
		}
		createdMs = append(createdMs, createdAt)
		messages = append(messages, map[string]string{
			"id":         id,
			"role":       role,
			"content":    content,
			"created_at": db.EpochMsText(&createdAt),
		})
	}
	return messages, createdMs, rows.Err()
}

func buildSessionTurnsPayload(ctx context.Context, rq *db.RouteQueries, sessionID string) ([]map[string]any, []int64, error) {
	rows, err := rq.SessionTurnsWithMessages(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	turns := make([]map[string]any, 0)
	var createdMs []int64
	for rows.Next() {
		var id, role, content, model string
		var createdAt int64
		var cost float64
		var tokensIn, tokensOut int64
		if err := rows.Scan(&id, &role, &content, &createdAt, &model, &cost, &tokensIn, &tokensOut); err != nil {
			return nil, nil, fmt.Errorf("failed to read session turn row: %w", err)
		}
		createdMs = append(createdMs, createdAt)
		turns = append(turns, map[string]any{
			"id": id, "role": role, "content": content, "created_at": db.EpochMsText(&createdAt),
			"model": model, "cost": cost, "tokens_in": tokensIn, "tokens_out": tokensOut,
		})
	}
	return turns, createdMs, rows.Err()
}

func buildSessionFeedbackPayload(ctx context.Context, rq *db.RouteQueries, sessionID string) ([]map[string]any, error) {
	rows, err := rq.SessionFeedback(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	feedback := make([]map[string]any, 0)
	for rows.Next() {
		var id, turnID, source, createdAt string
		var grade int
		var comment *string
		if err := rows.Scan(&id, &turnID, &grade, &source, &comment, &createdAt); err != nil {
			return nil, fmt.Errorf("failed to read session feedback row: %w", err)
		}
		row := map[string]any{
			"id": id, "turn_id": turnID, "grade": grade,
			"source": source, "created_at": createdAt,
		}
		if comment != nil {
			row["comment"] = *comment
		}
		feedback = append(feedback, row)
	}
	return feedback, rows.Err()
}

// CreateSessionRecord creates a session through the shared session repository.
func CreateSessionRecord(ctx context.Context, store *db.Store, agentID, scope string) (map[string]string, error) {
	if store == nil {
		return nil, fmt.Errorf("session store is unavailable")
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		agentID = "default"
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = "dashboard"
	}
	id := db.NewID()
	scopeKey := scope + ":" + id
	if err := db.NewSessionRepository(store).CreateSession(ctx, id, agentID, scopeKey); err != nil {
		return nil, err
	}
	return map[string]string{"id": id, "session_id": id, "agent_id": agentID, "scope": scope}, nil
}

// ArchiveSessionRecord archives a session through the shared repository.
func ArchiveSessionRecord(ctx context.Context, store *db.Store, sessionID string) (map[string]string, error) {
	if store == nil {
		return nil, fmt.Errorf("session store is unavailable")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("session_id is required")
	}
	// Route through Store.ArchiveSession (not the bare SessionRepository) so post-archival
	// hooks fire — notably the promotion of the session summary to semantic memory.
	if err := store.ArchiveSession(ctx, sessionID); err != nil {
		return nil, err
	}
	return map[string]string{"status": "archived", "id": sessionID}, nil
}

// DeleteSessionRecord deletes a session through the shared repository.
func DeleteSessionRecord(ctx context.Context, store *db.Store, sessionID string) (map[string]string, error) {
	if store == nil {
		return nil, fmt.Errorf("session store is unavailable")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("session_id is required")
	}
	if err := db.NewSessionRepository(store).DeleteSession(ctx, sessionID); err != nil {
		return nil, err
	}
	return map[string]string{"status": "deleted", "id": sessionID}, nil
}
