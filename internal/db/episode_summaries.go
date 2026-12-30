package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// EpisodeSummaryClassification is the episodic_memory classification of an episode summary: what a
// turn was about, written by idle curation (migration 209, dreaming plan F2).
const EpisodeSummaryClassification = "episode_summary"

// Status values of episode_summary_log that the queries here read. A skipped turn held nothing
// worth a row ("Thanks"); it is final, as ok is.
const (
	EpisodeSummaryStatusOK      = "ok"
	EpisodeSummaryStatusSkipped = "skipped"
)

// EpisodeSummaryRepository is the persistence of episode summaries in idle memory curation
// (migration 209; internal/agent/memory/consolidation_episode_summary.go).
type EpisodeSummaryRepository struct {
	store *Store
}

// NewEpisodeSummaryRepository returns the episode summary repository of store.
func NewEpisodeSummaryRepository(store *Store) *EpisodeSummaryRepository {
	return &EpisodeSummaryRepository{store: store}
}

// PendingEpisode is one turn that waits for its summary: a principal message and the reply after it.
type PendingEpisode struct {
	MessageID, SessionID, Text string
	AtMillis                   int64
	ReplyID, Reply             string
	// UntrustedSource is the taint mark of the turn (message_untrusted_source), "" for a clean turn.
	UntrustedSource string
	Attempts        int
}

// machineScopePattern matches the scope key of a session that no person spoke in: the scheduler and
// agency runs pass no platform, so their dedicated session gets the scope ":<id>" (pipeline
// createSession). Their "user" message is a task prompt, not something the principal asked.
const machineScopePattern = ":%"

// PendingEpisodes returns up to limit turns, oldest first, that have no final summary record and
// fewer than maxAttempts failed ones. A turn is a principal message and the assistant reply that
// follows it; a message with no reply has no turn to summarize yet. When factMaxAttempts > 0, a
// turn also waits until fact extraction is done with its message (ok, or attempts at that limit),
// so the summary can name the message's facts. A session no person spoke in has no turns
// (machineScopePattern).
func (r *EpisodeSummaryRepository) PendingEpisodes(ctx context.Context, limit, maxAttempts, factMaxAttempts int) ([]PendingEpisode, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT m.id, m.session_id, m.content, m.created_at, rp.id, rp.content,
		        COALESCE(u.source, ''), COALESCE(l.attempts, 0)
		   FROM session_messages m
		   JOIN sessions s ON s.id = m.session_id
		   JOIN session_messages rp ON rp.id = (
		          SELECT x.id FROM session_messages x
		           WHERE x.session_id = m.session_id AND x.role IN ('user', 'assistant')
		             AND (x.created_at > m.created_at OR (x.created_at = m.created_at AND x.id > m.id))
		           ORDER BY x.created_at, x.id LIMIT 1)
		   LEFT JOIN message_untrusted_source u ON u.message_id = rp.id
		   LEFT JOIN episode_summary_log l ON l.message_id = m.id
		  WHERE m.role = 'user' AND TRIM(m.content) <> '' AND rp.role = 'assistant'
		    AND s.scope_key NOT LIKE ?`+nonBenchmarkScopeSQL("s")+nonAutonomousSessionSQL("s")+`
		    AND (l.message_id IS NULL OR (l.status NOT IN ('`+EpisodeSummaryStatusOK+`', '`+EpisodeSummaryStatusSkipped+`') AND l.attempts < ?))
		    AND (? = 0 OR EXISTS (
		          SELECT 1 FROM fact_extraction_log f
		           WHERE f.message_id = m.id AND (f.status = '`+ExtractionStatusOK+`' OR f.attempts >= ?)))
		  ORDER BY m.created_at, m.id
		  LIMIT ?`, machineScopePattern, maxAttempts, factMaxAttempts, factMaxAttempts, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PendingEpisode
	for rows.Next() {
		var e PendingEpisode
		if err := rows.Scan(&e.MessageID, &e.SessionID, &e.Text, &e.AtMillis, &e.ReplyID, &e.Reply,
			&e.UntrustedSource, &e.Attempts); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ContextMessage is one earlier message of a sitting.
type ContextMessage struct {
	Role, Content string
	// UntrustedSource is the taint mark of a reply made from outside-author text (KOP-311); "" when none.
	UntrustedSource string
}

// SittingBefore returns up to n user and assistant messages of the session before the message
// msgID (at atMillis), oldest first, that belong to its sitting: it stops at the first pause longer
// than gap. The context of an episode summary is its sitting, as the context of a turn is.
func (r *EpisodeSummaryRepository) SittingBefore(ctx context.Context, sessionID, msgID string, atMillis int64, n int, gap time.Duration) ([]ContextMessage, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT m.role, m.content, m.created_at, COALESCE(u.source, '') FROM session_messages m
		   LEFT JOIN message_untrusted_source u ON u.message_id = m.id
		  WHERE m.session_id = ? AND m.role IN ('user', 'assistant') AND TRIM(m.content) <> ''
		    AND (m.created_at < ? OR (m.created_at = ? AND m.id < ?))
		  ORDER BY m.created_at DESC, m.id DESC LIMIT ?`, sessionID, atMillis, atMillis, msgID, n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var newestFirst []ContextMessage
	next := atMillis
	for rows.Next() {
		var m ContextMessage
		var at int64
		if err := rows.Scan(&m.Role, &m.Content, &at, &m.UntrustedSource); err != nil {
			return nil, err
		}
		if time.Duration(next-at)*time.Millisecond > gap {
			break
		}
		newestFirst = append(newestFirst, m)
		next = at
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ContextMessage, len(newestFirst))
	for i, m := range newestFirst {
		out[len(newestFirst)-1-i] = m
	}
	return out, nil
}

// MessageFactIDs returns the ids of the typed facts extracted from message msgID.
func (r *EpisodeSummaryRepository) MessageFactIDs(ctx context.Context, msgID string) ([]string, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT id FROM knowledge_facts WHERE source_table = 'session_messages' AND source_id = ? ORDER BY id`, msgID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// EpisodeSummaryRow is the episodic row of one summary.
type EpisodeSummaryRow struct {
	Content, ContentJSON string
	Importance           int
}

// EpisodeSummaryRecord is one episode_summary_log row.
type EpisodeSummaryRecord struct {
	MessageID, SessionID, Status string
	At                           string // the message time, "2006-01-02 15:04:05" UTC
	Attempts                     int
	UntrustedSource              string
	Model, Request, Response     string
	Error                        string
	Millis                       int64
}

// CommitEpisodeSummary writes row (when not nil) and the record of rec in one transaction, and only
// while the message still exists (else ErrMessageGone). The row is an active episodic row dated at
// the message; a turn that read outside-author text marks it in the same transaction (KOP-311).
func (r *EpisodeSummaryRepository) CommitEpisodeSummary(ctx context.Context, rec EpisodeSummaryRecord, row *EpisodeSummaryRow) error {
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := messageExists(ctx, tx, rec.MessageID); err != nil {
			return err
		}
		var episodicID any
		if row != nil {
			id := NewID()
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO episodic_memory (id, classification, content, content_json, importance, created_at)
				 VALUES (?, ?, ?, ?, ?, ?)`,
				id, EpisodeSummaryClassification, row.Content, row.ContentJSON, row.Importance, rec.At); err != nil {
				return fmt.Errorf("store episode summary: %w", err)
			}
			if rec.UntrustedSource != "" {
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO episodic_untrusted_source (episodic_id, source) VALUES (?, ?)`, id, rec.UntrustedSource); err != nil {
					return fmt.Errorf("mark episode summary: %w", err)
				}
			}
			episodicID = id
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO episode_summary_log (message_id, session_id, status, attempts, episodic_id, model, request, response, error, duration_ms, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, datetime('now'))
			 ON CONFLICT(message_id) DO UPDATE SET
			   status = excluded.status, attempts = excluded.attempts, episodic_id = excluded.episodic_id,
			   model = excluded.model, request = excluded.request, response = excluded.response,
			   error = excluded.error, duration_ms = excluded.duration_ms, updated_at = excluded.updated_at`,
			rec.MessageID, rec.SessionID, rec.Status, rec.Attempts, episodicID, rec.Model, rec.Request,
			rec.Response, rec.Error, rec.Millis)
		return err
	})
}

// markReplyUntrusted records that the turn of reply msgID read outside-author text (source names
// the tool). It runs in the transaction that stores the reply.
func markReplyUntrusted(ctx context.Context, q Querier, msgID, source string) error {
	if source == "" {
		return nil
	}
	if _, err := q.ExecContext(ctx,
		`INSERT OR REPLACE INTO message_untrusted_source (message_id, source) VALUES (?, ?)`, msgID, source); err != nil {
		return fmt.Errorf("mark reply untrusted: %w", err)
	}
	return nil
}

// episodeSummaryCascade deletes what episode summaries wrote for session ?1: the summary rows and
// their embeddings, the log, and the taint marks of its replies. It runs before session_messages,
// which the marks select through.
var episodeSummaryCascade = []struct{ label, sql string }{
	{"episode summary embeddings", `DELETE FROM embeddings WHERE source_table = 'episodic_memory'
	   AND source_id IN (SELECT episodic_id FROM episode_summary_log WHERE session_id = ?1 AND episodic_id IS NOT NULL)`},
	{"episode summaries", `DELETE FROM episodic_memory
	   WHERE id IN (SELECT episodic_id FROM episode_summary_log WHERE session_id = ?1 AND episodic_id IS NOT NULL)`},
	{"episode_summary_log", `DELETE FROM episode_summary_log WHERE session_id = ?1`},
	{"message_untrusted_source", `DELETE FROM message_untrusted_source
	   WHERE message_id IN (SELECT id FROM session_messages WHERE session_id = ?1)`},
}

// EpisodeMechanics is how one turn ran: the post-turn reflection (tools, outcome, model, time).
// It is diagnostic data for distillation and tool efficacy, not memory: recall does not read it.
type EpisodeMechanics struct {
	Content, ContentJSON     string
	Importance               int
	MemoryState, StateReason string
	UntrustedSource          string
}

// InsertEpisodeMechanics stores m (migration 209). The taint mark is a column, so the row never
// exists without it.
func InsertEpisodeMechanics(ctx context.Context, q Querier, m EpisodeMechanics) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO episode_mechanics (id, content, content_json, importance, memory_state, state_reason, untrusted_source)
		 VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''))`,
		NewID(), m.Content, m.ContentJSON, m.Importance, m.MemoryState, m.StateReason, m.UntrustedSource)
	return err
}
