package db

import (
	"context"
	"database/sql"
	"errors"
)

// SessionDigestRecord is the persisted runtime compaction digest for a session.
//
// DigestMessagesJSON holds the marshaled compact []llm.Message produced by the
// compaction engine. This package intentionally treats it as an opaque string so
// internal/db does not import internal/llm (which imports internal/db) — the
// memory package owns the marshal/unmarshal at the boundary.
type SessionDigestRecord struct {
	SessionID           string
	DigestMessagesJSON  string
	ProofSummary        string
	AllPreserved        bool
	SourceTokens        int
	DigestTokens        int
	SourceMessages      int    // count of leading source messages this digest represents (coverage boundary)
	BoundaryFingerprint string // identity of the last covered message; lets the consumer detect a slid window before splicing (empty on legacy rows)
}

// SessionDigestRepository persists per-session runtime compaction digests.
type SessionDigestRepository struct {
	q Querier
}

// NewSessionDigestRepository creates a session digest repository.
func NewSessionDigestRepository(q Querier) *SessionDigestRepository {
	return &SessionDigestRepository{q: q}
}

// Save inserts a new digest row for a session. It is a single short write
// (no surrounding transaction) so it never holds the serialized writer for long
// under contention, matching the checkpoint repo discipline.
func (r *SessionDigestRepository) Save(ctx context.Context, rec SessionDigestRecord) error {
	allPreserved := 0
	if rec.AllPreserved {
		allPreserved = 1
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO session_digests
		     (id, session_id, digest_messages_json, proof_summary, all_preserved, source_tokens, digest_tokens, source_messages, boundary_fingerprint)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		NewID(),
		rec.SessionID,
		rec.DigestMessagesJSON,
		rec.ProofSummary,
		allPreserved,
		rec.SourceTokens,
		rec.DigestTokens,
		rec.SourceMessages,
		rec.BoundaryFingerprint,
	)
	return err
}

// LoadLatest returns the most recent digest for a session, or (nil, nil) when no
// digest has been produced yet (a normal empty result, not an error).
func (r *SessionDigestRepository) LoadLatest(ctx context.Context, sessionID string) (*SessionDigestRecord, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT session_id,
		        digest_messages_json,
		        proof_summary,
		        all_preserved,
		        source_tokens,
		        digest_tokens,
		        source_messages,
		        COALESCE(boundary_fingerprint, '')
		   FROM session_digests
		  WHERE session_id = ?
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
		sessionID,
	)
	var rec SessionDigestRecord
	var allPreserved int
	err := row.Scan(
		&rec.SessionID,
		&rec.DigestMessagesJSON,
		&rec.ProofSummary,
		&allPreserved,
		&rec.SourceTokens,
		&rec.DigestTokens,
		&rec.SourceMessages,
		&rec.BoundaryFingerprint,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.AllPreserved = allPreserved == 1
	return &rec, nil
}
