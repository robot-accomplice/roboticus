package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"kopos/internal/core"
)

// Querier is the minimal interface for database read/write operations.
// Components should depend on this interface rather than *Store directly,
// enabling testing with in-memory stubs and enforcing the dependency rule.
type Querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Ensure *Store satisfies Querier at compile time.
var _ Querier = (*Store)(nil)

// QuerierOrNil returns s as a Querier, or a genuinely-nil Querier when s is nil.
// It exists to avoid the typed-nil-interface trap: assigning a nil *Store
// directly to a Querier field yields a NON-nil interface (wrapping a nil
// pointer), so callers that nil-check the field would proceed and panic. Use
// this when narrowing a possibly-nil *Store to a Querier field that is nil-checked.
func QuerierOrNil(s *Store) Querier {
	if s == nil {
		return nil
	}
	return s
}

// SessionRepository handles session and message persistence.
type SessionRepository struct {
	q Querier
}

// NewSessionRepository creates a session repository.
func NewSessionRepository(q Querier) *SessionRepository {
	return &SessionRepository{q: q}
}

// CreateSession inserts a new session and returns its ID.
func (r *SessionRepository) CreateSession(ctx context.Context, id, agentID, scopeKey string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		id, agentID, scopeKey)
	return err
}

// DeleteSession removes a session and all dependent records.
// Must delete child rows in dependency order before the parent session,
// because SQLite enforces FK constraints when foreign_keys=ON.
//
// The whole cascade runs in a single transaction: a mid-cascade failure
// (e.g. SQLITE_BUSY under concurrent daemon workers) must NOT leave the
// session row deleted while child rows survive — that orphans tool_calls,
// turns, pipeline_traces, etc. with dangling references. Every step's error
// is propagated (fail loud), not discarded.
func (r *SessionRepository) DeleteSession(ctx context.Context, sessionID string) error {
	return r.inTx(ctx, func(q Querier) error {
		return deleteSessionCascade(ctx, q, sessionID)
	})
}

// inTx runs fn in one transaction when r.q is a *Store. When q is already a
// transaction (or another Querier), the caller owns atomicity; fn still
// propagates errors so a failure is not silently swallowed.
func (r *SessionRepository) inTx(ctx context.Context, fn func(q Querier) error) error {
	if store, ok := r.q.(*Store); ok {
		return store.InTx(ctx, func(tx *sql.Tx) error { return fn(tx) })
	}
	return fn(r.q)
}

// UserMessage is one operator message as stored in session_messages.
type UserMessage struct {
	ID               string
	SessionID        string
	Content          string
	ContentPartsJSON string
	TopicTag         string
}

// StoreUserTurn stores the operator message and opens its turn in one
// transaction (KOP-435). Before, a failed turn INSERT was only logged, which
// left a user message that no turn owns.
func (r *SessionRepository) StoreUserTurn(ctx context.Context, msg UserMessage, turnID string) error {
	return r.inTx(ctx, func(q Querier) error {
		if _, err := q.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, content_parts_json, topic_tag)
			 VALUES (?, ?, 'user', ?, ?, ?)`,
			msg.ID, msg.SessionID, msg.Content, msg.ContentPartsJSON, msg.TopicTag); err != nil {
			return fmt.Errorf("insert user message: %w", err)
		}
		return insertTurn(ctx, q, turnID, msg.SessionID)
	})
}

// CreateTurn opens a turn that has no user message of its own to store with it
// (the bot-command path).
func (r *SessionRepository) CreateTurn(ctx context.Context, turnID, sessionID string) error {
	return insertTurn(ctx, r.q, turnID, sessionID)
}

func insertTurn(ctx context.Context, q Querier, turnID, sessionID string) error {
	if _, err := q.ExecContext(ctx,
		`INSERT INTO turns (id, session_id) VALUES (?, ?)`, turnID, sessionID); err != nil {
		return fmt.Errorf("insert turn: %w", err)
	}
	return nil
}

// StoreAssistantReply stores an assistant reply and stamps the session's
// activity in one transaction (KOP-435). sessions.updated_at drives
// ListSessions order and the DB quiescence check, so a reply without its stamp
// leaves both stale. untrustedSource is the taint mark of the turn (KOP-311),
// "" for a clean turn: curation reads the reply later, without the turn's tool
// results, and learns the mark from message_untrusted_source.
func (r *SessionRepository) StoreAssistantReply(ctx context.Context, id, sessionID, content, topicTag, untrustedSource string) error {
	return r.inTx(ctx, func(q Querier) error {
		if turnID := core.TurnIDFromCtx(ctx); turnID != "" {
			if err := verifySessionWriterQ(ctx, q, sessionID, turnID); err != nil {
				return err
			}
		}
		if _, err := q.ExecContext(ctx,
			`INSERT INTO session_messages (id, session_id, role, content, topic_tag)
			 VALUES (?, ?, 'assistant', ?, ?)`,
			id, sessionID, content, topicTag); err != nil {
			return fmt.Errorf("insert assistant message: %w", err)
		}
		if err := markReplyUntrusted(ctx, q, id, untrustedSource); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx,
			`UPDATE sessions SET updated_at = CAST(unixepoch('subsec') * 1000 AS INTEGER) WHERE id = ?`,
			sessionID); err != nil {
			return fmt.Errorf("stamp session activity: %w", err)
		}
		return nil
	})
}

// deleteSessionCascade deletes a session and its dependents through the given
// Querier (a *sql.Tx in the normal path), children-first, aborting on the
// first error. Dependency graph (children → parent):
//
//	tool_calls / context_snapshots / turn_diagnostic_events → turns → sessions
//	turn_feedback → turns, sessions
//	turn_diagnostics / model_selection_events / approval_requests /
//	  session_model_performance → sessions
//	consent_requests / context_checkpoints / session_messages → sessions
//	embeddings(source_table='session_messages') → session_messages
//	pipeline_traces → sessions (+ react_traces → pipeline_traces)
//
// working_memory is intentionally NOT cascaded: its session_id is provenance for
// agent executive state that must outlive the session.
func deleteSessionCascade(ctx context.Context, q Querier, sessionID string) error {
	turnIDs, err := collectTurnIDs(ctx, q, sessionID)
	if err != nil {
		return fmt.Errorf("collect turn ids: %w", err)
	}

	for _, turnID := range turnIDs {
		if _, err := q.ExecContext(ctx, `DELETE FROM tool_calls WHERE turn_id = ?`, turnID); err != nil {
			return fmt.Errorf("delete tool_calls: %w", err)
		}
		if _, err := q.ExecContext(ctx, `DELETE FROM context_snapshots WHERE turn_id = ?`, turnID); err != nil {
			return fmt.Errorf("delete context_snapshots: %w", err)
		}
		// turn_diagnostic_events is keyed by turn_id (no session_id column); its
		// event trail must die with its turn or it orphans (recurring-source #1).
		if _, err := q.ExecContext(ctx, `DELETE FROM turn_diagnostic_events WHERE turn_id = ?`, turnID); err != nil {
			return fmt.Errorf("delete turn_diagnostic_events: %w", err)
		}
	}

	// Embeddings of this session's messages are keyed by (source_table,
	// source_id); they orphan when the session_messages rows are deleted below.
	if _, err := q.ExecContext(ctx,
		`DELETE FROM embeddings
		  WHERE source_table = 'session_messages'
		    AND source_id IN (SELECT id FROM session_messages WHERE session_id = ?)`, sessionID); err != nil {
		return fmt.Errorf("delete session_message embeddings: %w", err)
	}
	// What episode summaries wrote for this session (migration 209), before its messages go below.
	for _, s := range episodeSummaryCascade {
		if _, err := q.ExecContext(ctx, s.sql, sessionID); err != nil {
			return fmt.Errorf("delete %s: %w", s.label, err)
		}
	}
	// What the durability step wrote for this session's facts (migration 210), before the facts go below.
	for _, s := range durabilityCascade {
		if _, err := q.ExecContext(ctx, s.sql, sessionID); err != nil {
			return fmt.Errorf("delete %s: %w", s.label, err)
		}
	}
	// What the correction step wrote for this session's messages (migration 211).
	for _, s := range correctionCascade {
		if _, err := q.ExecContext(ctx, s.sql, sessionID); err != nil {
			return fmt.Errorf("delete %s: %w", s.label, err)
		}
	}
	// What entity typing wrote for this session's facts (migration 207), before the facts go below.
	for _, s := range entityCascade {
		if _, err := q.ExecContext(ctx, s.sql, sessionID); err != nil {
			return fmt.Errorf("delete %s: %w", s.label, err)
		}
	}

	stmts := []struct {
		label string
		sql   string
	}{
		{"turn_feedback", `DELETE FROM turn_feedback WHERE session_id = ?`},
		// session-scoped dependents added after the original cascade. Each was
		// either silently orphaned (no FK) or — for session_model_performance,
		// which has a sessions(id) FK — would fail the DELETE FROM sessions below
		// under foreign_keys=ON if a row existed (recurring-source #1).
		// working_memory is intentionally excluded: its session_id is provenance,
		// not ownership, and the agent's executive scratch state must outlive the
		// session (its lifecycle is owned by repairAgencyChurnArtifacts).
		{"turn_diagnostics", `DELETE FROM turn_diagnostics WHERE session_id = ?`},
		{"turn_interruptions", `DELETE FROM turn_interruptions WHERE session_id = ?`},
		{"model_selection_events", `DELETE FROM model_selection_events WHERE session_id = ?`},
		{"approval_requests", `DELETE FROM approval_requests WHERE session_id = ?`},
		{"session_model_performance", `DELETE FROM session_model_performance WHERE session_id = ?`},
		{"turns", `DELETE FROM turns WHERE session_id = ?`},
		// Facts extracted from this session's messages (migration 205) go with the session: the
		// sentence row and its embedding when no other message states the same fact, the typed
		// row, and the extraction record, which holds the exact request bytes. They must run
		// before session_messages, which they select through. ?1 is the session id.
		{"fact embeddings", `DELETE FROM embeddings WHERE source_table = 'semantic_memory' AND source_id IN (` + sessionOnlyFactSQL + `)`},
		{"fact sentences", `DELETE FROM semantic_memory WHERE id IN (` + sessionOnlyFactSQL + `)`},
		{"knowledge_facts", `DELETE FROM knowledge_facts AS f WHERE ` + factOfSessionSQL("f")},
		{"fact_extraction_log", `DELETE FROM fact_extraction_log WHERE session_id = ?1`},
		{"source_extraction_log", `DELETE FROM source_extraction_log WHERE session_id = ?1`},
		{"image_description_log", `DELETE FROM image_description_log WHERE session_id = ?1`},
		{"session_messages", `DELETE FROM session_messages WHERE session_id = ?`},
		{"context_checkpoints", `DELETE FROM context_checkpoints WHERE session_id = ?`},
		{"consent_requests", `DELETE FROM consent_requests WHERE session_id = ?`},
		// session_digests: the newest recurring-source #1 instance. Its session_id is
		// NOT NULL REFERENCES sessions(id) with no ON DELETE CASCADE, so under
		// foreign_keys=ON a digest made DELETE FROM sessions fail outright (error 787) —
		// breaking BOTH the age reaper and the user's own "delete this conversation".
		// Enumerating every sessions(id) FK against this list showed it was the only
		// dependent still missing.
		{"session_digests", `DELETE FROM session_digests WHERE session_id = ?`},
		{"react_traces", `DELETE FROM react_traces WHERE pipeline_trace_id IN (SELECT id FROM pipeline_traces WHERE session_id = ?)`},
		{"pipeline_traces", `DELETE FROM pipeline_traces WHERE session_id = ?`},
		{"sessions", `DELETE FROM sessions WHERE id = ?`},
	}
	for _, s := range stmts {
		if _, err := q.ExecContext(ctx, s.sql, sessionID); err != nil {
			return fmt.Errorf("delete %s: %w", s.label, err)
		}
	}
	return nil
}

// collectTurnIDs returns all turn IDs for a session (for grandchild cleanup),
// reading through the given Querier so it can run inside the delete transaction.
func collectTurnIDs(ctx context.Context, q Querier, sessionID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM turns WHERE session_id = ?`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			continue
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SetNickname updates a session's nickname.
func (r *SessionRepository) SetNickname(ctx context.Context, sessionID, nickname string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE sessions SET nickname = ? WHERE id = ?`,
		nickname, sessionID)
	return err
}

// FindActiveSession looks up an active session by agent and scope key.
func (r *SessionRepository) FindActiveSession(ctx context.Context, agentID, scopeKey string) (string, error) {
	var id string
	err := r.q.QueryRowContext(ctx,
		`SELECT id FROM sessions WHERE agent_id = ? AND scope_key = ? AND status = 'active'
		 ORDER BY created_at DESC LIMIT 1`,
		agentID, scopeKey).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// StoreMessage inserts a message into session_messages.
func (r *SessionRepository) StoreMessage(ctx context.Context, id, sessionID, role, content string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content) VALUES (?, ?, ?, ?)`,
		id, sessionID, role, content)
	return err
}

// LoadMessages loads recent messages for a session.
func (r *SessionRepository) LoadMessages(ctx context.Context, sessionID string, limit int) ([]SessionMessage, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, role, content, created_at FROM session_messages
		 WHERE session_id = ? ORDER BY created_at ASC LIMIT ?`,
		sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var msgs []SessionMessage
	for rows.Next() {
		var m SessionMessage
		var createdAt int64
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &createdAt); err != nil {
			continue
		}
		m.CreatedAt = TimeFromEpochMs(createdAt)
		msgs = append(msgs, m)
	}
	return msgs, nil
}

// SessionMessage represents a stored message.
//
// CreatedAt is a time.Time, not the column's raw epoch ms: session_messages.created_at is
// INTEGER (KOP-434), and a string field would hold the digits "1764..." that modernc's driver
// hands over without an error, which time.Parse then turns into the zero time in silence.
type SessionMessage struct {
	ID        string
	Role      string
	Content   string
	CreatedAt time.Time
}

// RecordInferenceCost stores inference cost data.
func (r *SessionRepository) RecordInferenceCost(ctx context.Context, id, model, provider string, tokensIn, tokensOut int, cost float64) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		id, model, provider, tokensIn, tokensOut, cost)
	return err
}

// HippocampusRegistry manages the schema-on-write table registry.
type HippocampusRegistry struct {
	q Querier
}

// NewHippocampusRegistry creates a hippocampus registry.
func NewHippocampusRegistry(q Querier) *HippocampusRegistry {
	return &HippocampusRegistry{q: q}
}

// RegisterTable records a table's existence and schema in the hippocampus.
func (h *HippocampusRegistry) RegisterTable(ctx context.Context, tableName, description, columnsJSON string) error {
	_, err := h.q.ExecContext(ctx,
		`INSERT INTO hippocampus (table_name, description, columns_json)
		 VALUES (?, ?, ?)
		 ON CONFLICT(table_name) DO UPDATE SET
		   description = excluded.description,
		   columns_json = excluded.columns_json,
		   updated_at = datetime('now')`,
		tableName, description, columnsJSON)
	return err
}

// ListTables returns all registered tables.
func (h *HippocampusRegistry) ListTables(ctx context.Context) ([]TableEntry, error) {
	rows, err := h.q.QueryContext(ctx,
		`SELECT table_name, description, columns_json, agent_owned FROM hippocampus ORDER BY table_name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var entries []TableEntry
	for rows.Next() {
		var e TableEntry
		if err := rows.Scan(&e.Name, &e.Description, &e.ColumnsJSON, &e.AgentOwned); err != nil {
			continue
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// SyncBuiltinTables registers all known schema tables in the hippocampus.
func (h *HippocampusRegistry) SyncBuiltinTables(ctx context.Context) error {
	tables := []TableEntry{
		{"sessions", "Active and archived agent sessions", `["id","agent_id","scope_key","status","model","nickname","created_at","updated_at","metadata","cross_channel_consent"]`, false},
		{"session_messages", "Messages within sessions", `["id","session_id","parent_id","role","content","usage_json","created_at"]`, false},
		{"turns", "Agent reasoning turns", `["id","session_id","thinking","input_tokens","output_tokens","model","latency_ms","created_at"]`, false},
		{"working_memory", "Active session context", `["id","session_id","entry_type","content","importance","created_at"]`, false},
		{"episodic_memory", "Past events with temporal decay", `["id","classification","content","importance","created_at"]`, false},
		{"semantic_memory", "Structured knowledge", `["id","category","key","value","confidence","created_at","updated_at"]`, false},
		{"procedural_memory", "Tool usage statistics", `["id","name","steps","success_count","failure_count","created_at","updated_at"]`, false},
		{"relationship_memory", "Entity interaction tracking", `["id","entity_id","entity_name","trust_score","interaction_summary","interaction_count","last_interaction","created_at","updated_at","source"]`, false},
		{"place_memory", "Places named in extracted facts", `["id","place_id","place_name","mention_count","last_mentioned","created_at","updated_at"]`, false},
		{"knowledge_facts", "Typed graph facts and dependencies", `["id","subject","relation","object","source_table","source_id","confidence","created_at","updated_at"]`, false},
		{"cron_jobs", "Scheduled jobs", `["id","name","description","enabled","schedule_kind","schedule_expr","schedule_every_ms","schedule_tz","agent_id","session_target","payload_json","delivery_mode","delivery_channel","delivery_recipient","last_run_at","last_status","next_run_at"]`, false},
		{"cron_runs", "Job execution history", `["id","job_id","status","duration_ms","error_msg","timestamp"]`, false},
		{"inference_costs", "LLM inference cost tracking", `["id","model","provider","tokens_in","tokens_out","cost","tier","cached","created_at"]`, false},
		{"delivery_queue", "Outbound message delivery", `["id","channel","recipient_id","content","idempotency_key","status","attempts","max_attempts","next_retry_at","last_error","created_at"]`, false},
		{"sub_agents", "Registered sub-agents", `["id","name","display_name","model","fallback_models_json","role","description","skills_json","enabled","created_at"]`, false},
		{"embeddings", "Vector embeddings", `["id","source_table","source_id","content_preview","embedding_blob","dimensions","created_at"]`, false},
		{"turn_feedback", "User feedback on turns", `["id","turn_id","session_id","grade","source","comment","created_at"]`, false},
		{"hippocampus", "Schema registry (this table)", `["table_name","description","columns_json","created_by","agent_owned","created_at","updated_at"]`, false},
	}

	for _, t := range tables {
		if err := h.RegisterTable(ctx, t.Name, t.Description, t.ColumnsJSON); err != nil {
			return err
		}
	}
	return nil
}

// TableEntry represents a registered table.
type TableEntry struct {
	Name        string
	Description string
	ColumnsJSON string
	AgentOwned  bool
}

// factOfSessionSQL is true for a knowledge_facts row (alias a) whose source belongs to session ?1: a
// message of the session, or a tool result of the session that source extraction read (migration
// 212). The tool result is found through source_extraction_log, because the session delete removes
// tool_calls and turns before the facts. Every fact cascade uses this one predicate.
func factOfSessionSQL(a string) string {
	return `((` + a + `.source_table = 'session_messages'
	    AND ` + a + `.source_id IN (SELECT id FROM session_messages WHERE session_id = ?1))
	  OR (` + a + `.source_table = '` + SourceTableToolCalls + `'
	    AND ` + a + `.source_id IN (SELECT tool_call_id FROM source_extraction_log WHERE session_id = ?1)))`
}

// sessionOnlyFactSQL selects the fact sentence rows (semantic_memory, category 'fact') that only
// the sources of session ?1 state. A sentence that a source of another session also states stays.
var sessionOnlyFactSQL = `SELECT k.semantic_id FROM knowledge_facts k
	  WHERE k.semantic_id IS NOT NULL AND ` + factOfSessionSQL("k") + `
	    AND NOT EXISTS (SELECT 1 FROM knowledge_facts o
	          WHERE o.semantic_id = k.semantic_id AND NOT ` + factOfSessionSQL("o") + `)`
