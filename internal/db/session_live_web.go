package db

import (
	"context"
	"database/sql"
	"strings"
)

// SetSessionMessageLiveWeb persists the turn classifier's live-web verdict on a
// user message so later continuation turns can read it instead of re-embedding
// prior turns (KOP-467).
func SetSessionMessageLiveWeb(ctx context.Context, store *Store, messageID string, leans bool) error {
	if store == nil || strings.TrimSpace(messageID) == "" {
		return nil
	}
	v := 0
	if leans {
		v = 1
	}
	_, err := store.ExecContext(ctx,
		`UPDATE session_messages SET leans_live_web = ? WHERE id = ?`,
		v, messageID,
	)
	return err
}

// FindPriorLiveWebMessage reads up to limit most recent prior user messages in
// sessionID (excluding currentMsgID) and returns the nearest one with a stored
// live-web verdict of 1.
//
// resolved is true when every examined message up to limit carried a stored
// verdict (or a live-web hit was found before any NULL), meaning the caller needs
// zero fallback embed calls. resolved is false when a pre-migration/unclassified
// NULL row was encountered before a hit, signaling the caller to fall back to the
// bounded in-memory classifier walk.
func FindPriorLiveWebMessage(ctx context.Context, store *Store, sessionID, currentMsgID string, limit int) (content string, resolved bool, err error) {
	if store == nil || strings.TrimSpace(sessionID) == "" || limit <= 0 {
		return "", false, nil
	}
	rows, err := store.QueryContext(ctx,
		`SELECT content, leans_live_web
		   FROM session_messages
		  WHERE session_id = ?
		    AND role = 'user'
		    AND TRIM(content) <> ''
		    AND id <> ?
		  ORDER BY created_at DESC, id DESC
		  LIMIT ?`,
		sessionID, currentMsgID, limit,
	)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = rows.Close() }()

	sawRows := false
	for rows.Next() {
		sawRows = true
		var msgContent string
		var leans sql.NullInt64
		if err := rows.Scan(&msgContent, &leans); err != nil {
			return "", false, err
		}
		trimmed := strings.TrimSpace(msgContent)
		if !leans.Valid {
			return "", false, nil
		}
		if leans.Int64 != 0 {
			return trimmed, true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	return "", sawRows, nil
}
