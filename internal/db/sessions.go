package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"roboticus/internal/core"
)

// Session represents a conversation session.
type Session struct {
	ID                  string
	AgentID             string
	ScopeKey            string
	Status              string
	Model               sql.NullString
	Nickname            sql.NullString
	CreatedAt           time.Time
	UpdatedAt           time.Time
	Metadata            sql.NullString
	CrossChannelConsent bool
}

// FindOrCreateSession returns the active session for the given agent and scope,
// creating one if none exists.
func (s *Store) FindOrCreateSession(ctx context.Context, agentID, scopeKey string) (*Session, error) {
	sess, err := s.FindActiveSession(ctx, agentID, scopeKey)
	if err != nil {
		return nil, err
	}
	if sess != nil {
		return sess, nil
	}

	id := newID()
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.ExecContext(ctx,
		`INSERT OR IGNORE INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, ?, ?, 'active', ?, ?)`,
		id, agentID, scopeKey, now, now,
	)
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "failed to create session", err)
	}

	// Re-query to handle the race: if another instance created the session
	// between our initial check and the INSERT OR IGNORE, we pick up theirs.
	return s.FindActiveSession(ctx, agentID, scopeKey)
}

// FindActiveSession returns the active session for the given agent and scope, or nil.
func (s *Store) FindActiveSession(ctx context.Context, agentID, scopeKey string) (*Session, error) {
	row := s.QueryRowContext(ctx,
		`SELECT id, agent_id, scope_key, status, model, nickname,
		        created_at, updated_at, metadata, cross_channel_consent
		 FROM sessions
		 WHERE agent_id = ? AND scope_key = ? AND status = 'active'
		 LIMIT 1`,
		agentID, scopeKey,
	)

	sess := &Session{}
	var createdAt, updatedAt string
	var consent int
	err := row.Scan(
		&sess.ID, &sess.AgentID, &sess.ScopeKey, &sess.Status,
		&sess.Model, &sess.Nickname,
		&createdAt, &updatedAt,
		&sess.Metadata, &consent,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "failed to find session", err)
	}

	sess.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
	sess.UpdatedAt, _ = time.Parse(time.RFC3339, updatedAt)
	sess.CrossChannelConsent = consent != 0
	return sess, nil
}

// GetSession returns a session by ID.
func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	row := s.QueryRowContext(ctx,
		`SELECT id, agent_id, scope_key, status, model, nickname,
		        created_at, updated_at, metadata, cross_channel_consent
		 FROM sessions WHERE id = ?`,
		id,
	)

	sess := &Session{}
	var createdAt, updatedAt string
	var consent int
	err := row.Scan(
		&sess.ID, &sess.AgentID, &sess.ScopeKey, &sess.Status,
		&sess.Model, &sess.Nickname,
		&createdAt, &updatedAt,
		&sess.Metadata, &consent,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "failed to get session", err)
	}

	sess.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
	sess.UpdatedAt, _ = time.Parse(time.RFC3339, updatedAt)
	sess.CrossChannelConsent = consent != 0
	return sess, nil
}

// RequireSessionExists verifies that a session exists and translates the
// persistence sentinel into the project-wide not-found error boundary.
func (s *Store) RequireSessionExists(ctx context.Context, id string) error {
	var existingID string
	err := s.QueryRowContext(ctx,
		`SELECT id FROM sessions WHERE id = ? LIMIT 1`,
		id,
	).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return core.NewError(core.ErrNotFound, "session not found")
	}
	if err != nil {
		return core.WrapError(core.ErrDatabase, "failed to verify session", err)
	}
	return nil
}

// ArchiveSession sets a session's status to 'archived' and fires post-archival hooks.
func (s *Store) ArchiveSession(ctx context.Context, id string) error {
	_, err := s.ExecContext(ctx,
		`UPDATE sessions SET status = 'archived', updated_at = datetime('now') WHERE id = ?`,
		id,
	)
	if err != nil {
		return core.WrapError(core.ErrDatabase, "failed to archive session", err)
	}
	// Fire post-archival callbacks (best-effort — hook errors don't block archival).
	for _, cb := range s.onSessionArchived {
		func() {
			defer func() { _ = recover() }() // Don't let panicking hooks block archival.
			cb(ctx, id)
		}()
	}
	return nil
}

// ListSessions returns sessions for the given agent, most-recently-ACTIVE first.
//
// It used to order by updated_at, which is meaningless as recency here: updated_at is only ever
// bumped on ARCHIVE (never per turn or message), so the list ranked the most recently ARCHIVED
// session at the top while a conversation someone used an hour ago sank to wherever it was
// created. Recency is real last activity, so it is derived the same way the session-expiry and
// reap predicates derive dormancy: from the turns/messages themselves.
//
// A grouped subquery, not a correlated one: this is a single pass over each child table riding
// idx_turns_session / idx_session_messages_session, rather than a MAX lookup re-run per session
// row. Bumping sessions.updated_at per turn would be the other fix and is deliberately NOT taken
// -- it puts a write on the serialized writer for every single turn.
func (s *Store) ListSessions(ctx context.Context, agentID string, limit int) ([]Session, error) {
	rows, err := s.QueryContext(ctx,
		`SELECT s.id, s.agent_id, s.scope_key, s.status, s.model, s.nickname,
		        s.created_at, s.updated_at, s.metadata, s.cross_channel_consent
		 FROM sessions s
		 LEFT JOIN (SELECT session_id, MAX(created_at) AS last_at FROM turns GROUP BY session_id) lt
		        ON lt.session_id = s.id
		 LEFT JOIN (SELECT session_id, MAX(created_at) AS last_at FROM session_messages GROUP BY session_id) lm
		        ON lm.session_id = s.id
		 WHERE s.agent_id = ?
		 ORDER BY MAX(COALESCE(lt.last_at, ''), COALESCE(lm.last_at, ''), s.created_at) DESC
		 LIMIT ?`,
		agentID, limit,
	)
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "failed to list sessions", err)
	}
	defer func() { _ = rows.Close() }()

	var sessions []Session
	for rows.Next() {
		var sess Session
		var createdAt, updatedAt string
		var consent int
		if err := rows.Scan(
			&sess.ID, &sess.AgentID, &sess.ScopeKey, &sess.Status,
			&sess.Model, &sess.Nickname,
			&createdAt, &updatedAt,
			&sess.Metadata, &consent,
		); err != nil {
			return nil, core.WrapError(core.ErrDatabase, "failed to scan session", err)
		}
		sess.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
		sess.UpdatedAt, _ = time.Parse(time.RFC3339, updatedAt)
		sess.CrossChannelConsent = consent != 0
		sessions = append(sessions, sess)
	}
	return sessions, rows.Err()
}

// InsertMessage stores a session message.
func (s *Store) InsertMessage(ctx context.Context, sessionID, role, content string) (string, error) {
	id := newID()
	_, err := s.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at)
		 VALUES (?, ?, ?, ?, datetime('now'))`,
		id, sessionID, role, content,
	)
	if err != nil {
		return "", core.WrapError(core.ErrDatabase, "failed to insert message", err)
	}
	return id, nil
}

// newID generates a unique ID using crypto/rand.
func newID() string {
	b := make([]byte, 16)
	if _, err := readRandom(b); err != nil {
		panic("db.newID: crypto/rand failed: " + err.Error())
	}
	return encodeHex(b)
}
