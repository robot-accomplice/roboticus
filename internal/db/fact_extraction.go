package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// FactRepository is the persistence of fact extraction and photo description in idle memory
// curation (migrations 205 and 206; internal/agent/memory/consolidation_fact_extraction.go).
type FactRepository struct {
	store *Store
}

// NewFactRepository returns the fact extraction repository of store.
func NewFactRepository(store *Store) *FactRepository {
	return &FactRepository{store: store}
}

// ErrMessageGone means the message was deleted (with its session) while its request ran.
var ErrMessageGone = errors.New("message no longer exists")

// Status values of fact_extraction_log and image_description_log that the queries here read.
const (
	ExtractionStatusOK = "ok"
)

// imagePartsSQL is true for a session_messages row (alias m) whose stored parts hold an image, and
// false (never NULL) for one with no stored parts: a NULL would drop the row from a NOT (...) filter.
const imagePartsSQL = `(COALESCE(m.content_parts_json, '') LIKE '%"type":"image_base64"%'
	OR COALESCE(m.content_parts_json, '') LIKE '%"type":"image_url"%'
	OR COALESCE(m.content_parts_json, '') LIKE '%"type":"camera_frame"%')`

// PendingFactUnit is one principal message that waits for fact extraction.
type PendingFactUnit struct {
	MessageID, SessionID, Speaker, Text string
	AtMillis                            int64
	Attempts                            int
	// PhotoDescription and PhotoModel are the stored description of the message's photo, when
	// there is one.
	PhotoDescription, PhotoModel string
}

// PendingFactUnits returns up to limit principal messages, oldest first, that have no successful
// extraction and fewer than maxAttempts failed ones. A message waits until its exchange is over:
// its session is not active, or a reply follows it. When waitForImages is true, a message with a
// photo also waits until its description is stored or its description attempts reached
// maxAttempts.
func (r *FactRepository) PendingFactUnits(ctx context.Context, limit, maxAttempts int, waitForImages bool) ([]PendingFactUnit, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT m.id, m.session_id, m.content, m.created_at, s.scope_key, COALESCE(l.attempts, 0),
		        COALESCE(d.description, ''), COALESCE(d.model, '')
		   FROM session_messages m
		   JOIN sessions s ON s.id = m.session_id
		   LEFT JOIN fact_extraction_log l ON l.message_id = m.id
		   LEFT JOIN image_description_log d ON d.message_id = m.id AND d.status = '`+ExtractionStatusOK+`'
		  WHERE m.role = 'user' AND TRIM(m.content) <> ''
		    AND (l.message_id IS NULL OR (l.status <> '`+ExtractionStatusOK+`' AND l.attempts < ?))
		    AND NOT (? AND `+imagePartsSQL+` AND NOT EXISTS (
		          SELECT 1 FROM image_description_log w
		           WHERE w.message_id = m.id AND (w.status = '`+ExtractionStatusOK+`' OR w.attempts >= ?)))
		    AND (s.status <> 'active' OR EXISTS (
		          SELECT 1 FROM session_messages r
		           WHERE r.session_id = m.session_id AND r.role = 'assistant' AND r.created_at >= m.created_at AND r.id <> m.id))
		  ORDER BY m.created_at, m.id
		  LIMIT ?`, maxAttempts, waitForImages, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var units []PendingFactUnit
	for rows.Next() {
		var u PendingFactUnit
		if err := rows.Scan(&u.MessageID, &u.SessionID, &u.Text, &u.AtMillis, &u.Speaker, &u.Attempts,
			&u.PhotoDescription, &u.PhotoModel); err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	return units, rows.Err()
}

// NeighbourMessage returns the user or assistant message next to message msgID (at atMillis) in
// its session: the one before when before is true, else the one after. ok is false when there is
// none.
func (r *FactRepository) NeighbourMessage(ctx context.Context, sessionID, msgID string, atMillis int64, before bool) (role, content string, ok bool, err error) {
	cmp, order := ">", "ASC"
	if before {
		cmp, order = "<", "DESC"
	}
	err = r.store.QueryRowContext(ctx,
		`SELECT role, content FROM session_messages
		  WHERE session_id = ? AND role IN ('user', 'assistant')
		    AND (created_at `+cmp+` ? OR (created_at = ? AND id `+cmp+` ?))
		  ORDER BY created_at `+order+`, id `+order+` LIMIT 1`,
		sessionID, atMillis, atMillis, msgID).Scan(&role, &content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return role, content, err == nil, err
}

// StoredFact is one extracted fact as it is written: its sentence (a semantic_memory row) and its
// triple (a knowledge_facts row linked to the sentence and to the message).
type StoredFact struct {
	Category, Key, Sentence, Provenance string
	FactID, Subject, Relation, Object   string
	SourceTable, ValidUntil             string
	Confidence                          float64
}

// FactExtractionRecord is one fact_extraction_log row.
type FactExtractionRecord struct {
	MessageID, SessionID, Speaker, Status string
	At                                    string // the message time, "2006-01-02 15:04:05" UTC
	Attempts                              int
	Strict                                bool
	Model, Request, Response, Error       string
	Millis                                int64
}

// CommitFactExtraction writes facts and the record of rec in one transaction, and only while the
// message still exists (else ErrMessageGone). A session deleted during the request then keeps
// nothing of it: the session delete removes what was written before it, and this check stops what
// would be written after it.
func (r *FactRepository) CommitFactExtraction(ctx context.Context, rec FactExtractionRecord, facts []StoredFact) error {
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := messageExists(ctx, tx, rec.MessageID); err != nil {
			return err
		}
		for _, f := range facts {
			if err := writeStoredFact(ctx, tx, rec, f); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO fact_extraction_log (message_id, session_id, status, attempts, strict_parse, facts_written, model, request, response, error, duration_ms, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, datetime('now'))
			 ON CONFLICT(message_id) DO UPDATE SET
			   status = excluded.status, attempts = excluded.attempts, strict_parse = excluded.strict_parse,
			   facts_written = excluded.facts_written, model = excluded.model, request = excluded.request,
			   response = excluded.response, error = excluded.error, duration_ms = excluded.duration_ms,
			   updated_at = excluded.updated_at`,
			rec.MessageID, rec.SessionID, rec.Status, rec.Attempts, rec.Strict, len(facts),
			rec.Model, rec.Request, rec.Response, rec.Error, rec.Millis)
		return err
	})
}

func messageExists(ctx context.Context, q Querier, msgID string) error {
	var one int
	switch err := q.QueryRowContext(ctx, `SELECT 1 FROM session_messages WHERE id = ?`, msgID).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrMessageGone
	default:
		return err
	}
}

// writeStoredFact stores one fact: its sentence as an active semantic row dated at the message (the
// same sentence stated again moves the date forward), and its triple, linked to the sentence and
// to the message.
func writeStoredFact(ctx context.Context, q Querier, rec FactExtractionRecord, f StoredFact) error {
	if _, err := q.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, provenance, source_label, created_at, updated_at, effective_date)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(category, key) DO UPDATE SET
		   updated_at = MAX(updated_at, excluded.updated_at),
		   effective_date = MAX(COALESCE(effective_date, ''), excluded.effective_date)`,
		NewID(), f.Category, f.Key, f.Sentence, f.Confidence, f.Provenance, rec.Speaker, rec.At, rec.At, rec.At); err != nil {
		return fmt.Errorf("store fact sentence: %w", err)
	}
	var semID string
	if err := q.QueryRowContext(ctx,
		`SELECT id FROM semantic_memory WHERE category = ? AND key = ?`, f.Category, f.Key).Scan(&semID); err != nil {
		return fmt.Errorf("read fact sentence id: %w", err)
	}
	if _, err := q.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, source_table, source_id, confidence, speaker, valid_until, semantic_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?)
		 ON CONFLICT(id) DO UPDATE SET
		   speaker = excluded.speaker, valid_until = excluded.valid_until,
		   semantic_id = excluded.semantic_id, updated_at = datetime('now')`,
		f.FactID, f.Subject, f.Relation, f.Object, f.SourceTable, rec.MessageID, f.Confidence, rec.Speaker, f.ValidUntil, semID); err != nil {
		return fmt.Errorf("store fact triple: %w", err)
	}
	return nil
}

// PendingImageUnit is one principal message with a photo that waits for its description.
type PendingImageUnit struct {
	MessageID, SessionID, PartsJSON string
	Attempts                        int
}

// PendingImageUnits returns up to limit principal messages with a photo, oldest first, that have
// no description and fewer than maxAttempts failed ones.
func (r *FactRepository) PendingImageUnits(ctx context.Context, limit, maxAttempts int) ([]PendingImageUnit, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT m.id, m.session_id, m.content_parts_json, COALESCE(l.attempts, 0)
		   FROM session_messages m
		   LEFT JOIN image_description_log l ON l.message_id = m.id
		  WHERE m.role = 'user' AND `+imagePartsSQL+`
		    AND (l.message_id IS NULL OR (l.status <> '`+ExtractionStatusOK+`' AND l.attempts < ?))
		  ORDER BY m.created_at, m.id
		  LIMIT ?`, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var units []PendingImageUnit
	for rows.Next() {
		var u PendingImageUnit
		if err := rows.Scan(&u.MessageID, &u.SessionID, &u.PartsJSON, &u.Attempts); err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	return units, rows.Err()
}

// ImageDescriptionRecord is one image_description_log row.
type ImageDescriptionRecord struct {
	MessageID, SessionID, Status, Description string
	Attempts                                  int
	Model, Request, Response, Error           string
	Millis                                    int64
}

// CommitImageDescription records rec while the message still exists (else ErrMessageGone). A new
// description also clears the message's fact extraction record, so its facts are extracted again
// with the description.
func (r *FactRepository) CommitImageDescription(ctx context.Context, rec ImageDescriptionRecord) error {
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := messageExists(ctx, tx, rec.MessageID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO image_description_log (message_id, session_id, status, attempts, description, model, request, response, error, duration_ms, updated_at)
			 VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''), ?, datetime('now'))
			 ON CONFLICT(message_id) DO UPDATE SET
			   status = excluded.status, attempts = excluded.attempts, description = excluded.description,
			   model = excluded.model, request = excluded.request, response = excluded.response,
			   error = excluded.error, duration_ms = excluded.duration_ms, updated_at = excluded.updated_at`,
			rec.MessageID, rec.SessionID, rec.Status, rec.Attempts, rec.Description, rec.Model, rec.Request,
			rec.Response, rec.Error, rec.Millis); err != nil {
			return fmt.Errorf("record photo description: %w", err)
		}
		if rec.Status != ExtractionStatusOK {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM fact_extraction_log WHERE message_id = ?`, rec.MessageID)
		return err
	})
}

// ReplyKnowledgeCategory is the semantic category the turn ingest stored assistant replies under,
// until fact extraction replaced it (issue #32).
const ReplyKnowledgeCategory = "knowledge"

// RetireReplyKnowledge marks every active reply row stale with reason, and returns how many.
func (r *FactRepository) RetireReplyKnowledge(ctx context.Context, reason string) (int, error) {
	res, err := r.store.ExecContext(ctx,
		`UPDATE semantic_memory SET memory_state = 'stale', state_reason = ?, updated_at = datetime('now')
		  WHERE category = ? AND memory_state = 'active'`, reason, ReplyKnowledgeCategory)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// EarlierPrincipalMessages returns up to n principal messages of the session sent before the
// message (msgID at atMillis), oldest first.
func (r *FactRepository) EarlierPrincipalMessages(ctx context.Context, sessionID, msgID string, atMillis int64, n int) ([]string, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT content FROM (
		   SELECT content, created_at, id FROM session_messages
		    WHERE session_id = ? AND role = 'user'
		      AND (created_at < ? OR (created_at = ? AND id < ?))
		    ORDER BY created_at DESC, id DESC LIMIT ?)
		  ORDER BY created_at ASC, id ASC`,
		sessionID, atMillis, atMillis, msgID, n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
