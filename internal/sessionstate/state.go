package sessionstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/textutil"
)

var ErrNotFound = errors.New("session not found")

var ErrInvalidFeedback = errors.New("invalid turn feedback")

type TurnFeedbackInput struct {
	TurnID    string
	SessionID string
	Grade     int
	Comment   string
}

type TurnFeedbackResult struct {
	ID string
}

type NicknameBackfillResult struct {
	Updated int `json:"updated"`
}

func BackfillNicknames(ctx context.Context, store *db.Store) (NicknameBackfillResult, error) {
	if store == nil {
		return NicknameBackfillResult{}, errors.New("session database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := db.NewRouteQueries(store).SessionsWithoutNicknames(ctx)
	if err != nil {
		return NicknameBackfillResult{}, err
	}
	defer func() { _ = rows.Close() }()

	repo := db.NewSessionRepository(store)
	var updated int
	for rows.Next() {
		var id string
		var firstMsg *string
		if err := rows.Scan(&id, &firstMsg); err != nil {
			return NicknameBackfillResult{}, fmt.Errorf("read nickname backfill row: %w", err)
		}
		if err := repo.SetNickname(ctx, id, backfillNicknameFromFirstMessage(firstMsg)); err != nil {
			return NicknameBackfillResult{}, err
		}
		updated++
	}
	if err := rows.Err(); err != nil {
		return NicknameBackfillResult{}, err
	}
	return NicknameBackfillResult{Updated: updated}, nil
}

func CreateTurnFeedback(ctx context.Context, store *db.Store, input TurnFeedbackInput) (TurnFeedbackResult, error) {
	if store == nil {
		return TurnFeedbackResult{}, errors.New("session database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if input.Grade < 1 || input.Grade > 5 {
		return TurnFeedbackResult{}, fmt.Errorf("%w: grade must be between 1 and 5", ErrInvalidFeedback)
	}
	rq := db.NewRouteQueries(store)
	sessionID := strings.TrimSpace(input.SessionID)
	if sessionID == "" {
		if err := rq.GetSessionIDForTurn(ctx, input.TurnID).Scan(&sessionID); err != nil {
			sessionID = ""
		}
	}
	feedbackID := db.NewID()
	if err := rq.InsertTurnFeedback(ctx, feedbackID, input.TurnID, sessionID, input.Grade, input.Comment); err != nil {
		return TurnFeedbackResult{}, err
	}
	return TurnFeedbackResult{ID: feedbackID}, nil
}

func UpdateTurnFeedback(ctx context.Context, store *db.Store, input TurnFeedbackInput) error {
	if store == nil {
		return errors.New("session database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if input.Grade < 1 || input.Grade > 5 {
		return fmt.Errorf("%w: grade must be between 1 and 5", ErrInvalidFeedback)
	}
	n, err := db.NewRouteQueries(store).UpdateTurnFeedback(ctx, input.TurnID, input.Grade, input.Comment)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func ReadSessions(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	if store == nil {
		return map[string]any{"sessions": []any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := db.NewRouteQueries(store).ListSessions(ctx, limit)
	if err != nil {
		if isMissingSchemaError(err) {
			return map[string]any{"sessions": []any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	sessions := make([]any, 0)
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
			return nil, err
		}
		session := map[string]any{
			"id":               id,
			"agent_id":         agentID,
			"scope":            scopeKey,
			"scope_key":        scopeKey,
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

func ReadSession(ctx context.Context, store *db.Store, id string) (map[string]any, error) {
	if store == nil {
		return nil, ErrNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	row := db.NewRouteQueries(store).GetSession(ctx, id)

	var agentID, scopeKey, status string
	var nickname *string
	var createdAt, updatedAt int64
	if err := row.Scan(&id, &agentID, &scopeKey, &status, &nickname, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) || isMissingSchemaError(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	session := map[string]any{
		"id":         id,
		"agent_id":   agentID,
		"scope":      scopeKey,
		"scope_key":  scopeKey,
		"status":     status,
		"created_at": db.EpochMsText(&createdAt),
		"updated_at": db.EpochMsText(&updatedAt),
	}
	if nickname != nil {
		session["nickname"] = *nickname
	}
	return session, nil
}

func ReadMessages(ctx context.Context, store *db.Store, sessionID string, limit int) (map[string]any, error) {
	if _, err := ReadSession(ctx, store, sessionID); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 200
	}
	rows, err := db.NewRouteQueries(store).SessionMessages(ctx, sessionID, limit)
	if err != nil {
		if isMissingSchemaError(err) {
			return map[string]any{"messages": []any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	messages := make([]any, 0)
	for rows.Next() {
		var id, role, content string
		var createdAt int64
		if err := rows.Scan(&id, &role, &content, &createdAt); err != nil {
			return nil, err
		}
		messages = append(messages, map[string]any{
			"id":         id,
			"role":       role,
			"content":    content,
			"created_at": db.EpochMsText(&createdAt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"messages": messages}, nil
}

func CreateSession(ctx context.Context, store *db.Store, agentID, scopeKey string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("session database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return nil, errors.New("agent id is required")
	}
	scopeKey = strings.TrimSpace(scopeKey)
	if scopeKey == "" {
		scopeKey = "api"
	}
	id := db.NewID()
	if err := db.NewSessionRepository(store).CreateSession(ctx, id, agentID, scopeKey); err != nil {
		return nil, err
	}
	return map[string]any{
		"id":        id,
		"agent_id":  agentID,
		"scope_key": scopeKey,
	}, nil
}

func DeleteSession(ctx context.Context, store *db.Store, sessionID string) error {
	if store == nil {
		return ErrNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ErrNotFound
	}
	if _, err := ReadSession(ctx, store, sessionID); err != nil {
		return err
	}
	return db.NewSessionRepository(store).DeleteSession(ctx, sessionID)
}

func isMissingSchemaError(err error) bool {
	return db.IsMissingRelation(err)
}

func backfillNicknameFromFirstMessage(firstMsg *string) string {
	if firstMsg == nil || *firstMsg == "" {
		return "Untitled"
	}
	nick := *firstMsg
	if len(nick) > 50 {
		nick = textutil.TruncateBytes(nick, 50)
	}
	return nick
}
