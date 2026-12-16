package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Persistence of source extraction in idle memory curation (migration 212;
// internal/agent/memory/consolidation_source_extraction.go): the facts in outside-author tool
// results.

// SourceTableToolCalls is knowledge_facts.source_table for a fact taken from a tool result.
const SourceTableToolCalls = "tool_calls"

// SourceTableSessionMessages is the source_table of a fact from a principal message.
const SourceTableSessionMessages = "session_messages"

// ErrToolCallGone means the tool call was deleted (with its session) while its request ran.
var ErrToolCallGone = errors.New("tool call no longer exists")

// Status values of source_extraction_log beyond the fact extraction ones.
const (
	SourceStatusDuplicate = "duplicate"
)

// SuccessfulToolNames returns the names of the tools that have a successful call with output.
func (r *FactRepository) SuccessfulToolNames(ctx context.Context) ([]string, error) {
	return r.strings(ctx, `SELECT DISTINCT tool_name FROM tool_calls
		WHERE status = 'success' AND TRIM(COALESCE(output, '')) <> '' ORDER BY tool_name`)
}

// PendingSourceCall is one successful tool call with chunks that wait for source extraction.
type PendingSourceCall struct {
	ID, SessionID, ToolName, Output string
	At                              string // the call time, "2006-01-02 15:04:05" UTC
	// Request is the principal's message that opened the call's turn, or "". StoreUserTurn writes
	// the message and the turn in one transaction, message first, so it is the session's last user
	// message at or before the turn start (both epoch ms). The call time cannot bound it: it is
	// second precision, and the next message can arrive within the same second (32 ms after a turn
	// start on a measured store).
	Request string
}

// PendingSourceCalls returns up to limit successful calls of the named tools, oldest first, that
// have a chunk still to extract: no record yet, a failed or cancelled chunk with fewer than
// maxAttempts attempts, or fewer records than chunks to send (at most maxChunks).
func (r *FactRepository) PendingSourceCalls(ctx context.Context, tools []string, limit, maxAttempts, maxChunks int) ([]PendingSourceCall, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(tools)+4)
	for _, t := range tools {
		args = append(args, t)
	}
	args = append(args, ExtractionStatusOK, maxAttempts, maxChunks, limit)
	rows, err := r.store.QueryContext(ctx,
		`SELECT t.id, u.session_id, t.tool_name, t.output, t.created_at,
		        COALESCE((SELECT m.content FROM session_messages m
		                   WHERE m.session_id = u.session_id AND m.role = 'user'
		                     AND m.created_at <= u.created_at
		                   ORDER BY m.created_at DESC, m.id DESC LIMIT 1), '')
		   FROM tool_calls t
		   JOIN turns u ON u.id = t.turn_id
		  WHERE t.status = 'success' AND TRIM(COALESCE(t.output, '')) <> ''
		    AND t.tool_name IN (?`+strings.Repeat(",?", len(tools)-1)+`)
		    AND (NOT EXISTS (SELECT 1 FROM source_extraction_log l WHERE l.tool_call_id = t.id)
		      OR EXISTS (SELECT 1 FROM source_extraction_log l WHERE l.tool_call_id = t.id
		                  AND l.status NOT IN (?, '`+SourceStatusDuplicate+`') AND l.attempts < ?)
		      OR (SELECT COUNT(*) FROM source_extraction_log l WHERE l.tool_call_id = t.id)
		         < MIN((SELECT MAX(chunks) FROM source_extraction_log l WHERE l.tool_call_id = t.id), ?))
		  ORDER BY t.created_at, t.id
		  LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PendingSourceCall
	for rows.Next() {
		var c PendingSourceCall
		if err := rows.Scan(&c.ID, &c.SessionID, &c.ToolName, &c.Output, &c.At, &c.Request); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SourceChunkState is the record of one chunk.
type SourceChunkState struct {
	Status   string
	Attempts int
}

// SourceChunkStates returns the record of each chunk of a call that has one, by chunk number.
func (r *FactRepository) SourceChunkStates(ctx context.Context, callID string) (map[int]SourceChunkState, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT chunk, status, attempts FROM source_extraction_log WHERE tool_call_id = ?`, callID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int]SourceChunkState{}
	for rows.Next() {
		var n int
		var s SourceChunkState
		if err := rows.Scan(&n, &s.Status, &s.Attempts); err != nil {
			return nil, err
		}
		out[n] = s
	}
	return out, rows.Err()
}

// ExtractedChunk returns "<call id>#<chunk>" of a chunk with the same text (sha) that was extracted
// successfully, or "" when there is none.
func (r *FactRepository) ExtractedChunk(ctx context.Context, sha string) (string, error) {
	var ref string
	err := r.store.QueryRowContext(ctx,
		`SELECT tool_call_id || '#' || chunk FROM source_extraction_log
		  WHERE chunk_sha = ? AND status = ? ORDER BY updated_at, tool_call_id, chunk LIMIT 1`,
		sha, ExtractionStatusOK).Scan(&ref)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ref, err
}

// SourceExtractionRecord is one source_extraction_log row.
type SourceExtractionRecord struct {
	ToolCallID, SessionID, ToolName, ChunkSHA, Status string
	Chunk, Chunks, Attempts                           int
	Strict                                            bool
	// Speaker is the source label of the facts (outside:<tool>); At is the call time.
	Speaker, At                           string
	DuplicateOf, Model, Request, Response string
	Error                                 string
	Millis                                int64
}

// CommitSourceExtraction writes facts and the record of rec in one transaction, and only while the
// tool call still exists (else ErrToolCallGone): a session deleted during the request keeps nothing
// of it.
func (r *FactRepository) CommitSourceExtraction(ctx context.Context, rec SourceExtractionRecord, facts []StoredFact) error {
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		var one int
		switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM tool_calls WHERE id = ?`, rec.ToolCallID).Scan(&one); {
		case errors.Is(err, sql.ErrNoRows):
			return ErrToolCallGone
		case err != nil:
			return err
		}
		for _, f := range facts {
			if err := writeStoredFact(ctx, tx, rec.Speaker, rec.At, rec.ToolCallID, f); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO source_extraction_log (tool_call_id, chunk, session_id, tool_name, chunk_sha, chunks, status,
			   attempts, strict_parse, facts_written, duplicate_of, model, request, response, error, duration_ms, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''), ?, datetime('now'))
			 ON CONFLICT(tool_call_id, chunk) DO UPDATE SET
			   chunk_sha = excluded.chunk_sha, chunks = excluded.chunks, status = excluded.status,
			   attempts = excluded.attempts, strict_parse = excluded.strict_parse,
			   facts_written = excluded.facts_written, duplicate_of = excluded.duplicate_of,
			   model = excluded.model, request = excluded.request, response = excluded.response,
			   error = excluded.error, duration_ms = excluded.duration_ms, updated_at = excluded.updated_at`,
			rec.ToolCallID, rec.Chunk, rec.SessionID, rec.ToolName, rec.ChunkSHA, rec.Chunks, rec.Status,
			rec.Attempts, rec.Strict, len(facts), rec.DuplicateOf, rec.Model, rec.Request, rec.Response,
			rec.Error, rec.Millis)
		if err != nil {
			return fmt.Errorf("record source extraction: %w", err)
		}
		return nil
	})
}

// OutsideFactShare counts the active fact rows that a source extraction wrote, and how many of
// those are durable. The durable count must stay 0: only the principal's facts can be durable.
func (r *FactRepository) OutsideFactShare(ctx context.Context) (facts, durable int, err error) {
	err = r.store.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(s.durability = 'durable'), 0) FROM semantic_memory s
		  WHERE s.category = 'fact' AND s.memory_state = 'active'
		    AND EXISTS (SELECT 1 FROM knowledge_facts k WHERE k.semantic_id = s.id AND k.source_table = ?)`,
		SourceTableToolCalls).Scan(&facts, &durable)
	return facts, durable, err
}

// OutsideSpeakerPrefix starts the speaker of a knowledge_facts row (and the source label of its
// semantic row) that source extraction took from a tool result: outside:<tool>.
const OutsideSpeakerPrefix = "outside:"

// KnowledgeFactOutsideSQL is the SQL expression that names the outside source of the
// knowledge_facts row aliased a: the tool that read it, or ” for a fact of the principal's own
// message. Every reader that shows a typed fact to the model selects it, so the KOP-311 turn
// taint follows a fact from a mail into the band, the graph and the recall tools.
//
// It fails closed: a row whose source is not a principal message is outside, named by its source
// table. Only a row that records session_messages as its source and no outside speaker is the
// principal's.
func KnowledgeFactOutsideSQL(a string) string {
	return "(CASE WHEN COALESCE(" + a + ".speaker, '') LIKE '" + OutsideSpeakerPrefix + "%'" +
		" THEN substr(" + a + ".speaker, " + strconv.Itoa(len(OutsideSpeakerPrefix)+1) + ")" +
		" WHEN COALESCE(" + a + ".source_table, '') = '" + SourceTableSessionMessages + "' THEN ''" +
		" ELSE COALESCE(NULLIF(" + a + ".source_table, ''), 'unknown') END)"
}

// KnowledgeFactOutside returns the outside source of one knowledge_facts row
// (KnowledgeFactOutsideSQL): the tool that read it, or "" for a fact of a principal message.
func (r *FactRepository) KnowledgeFactOutside(ctx context.Context, id string) (string, error) {
	var source string
	err := r.store.QueryRowContext(ctx,
		`SELECT `+KnowledgeFactOutsideSQL("knowledge_facts")+` FROM knowledge_facts WHERE id = ?`, id).Scan(&source)
	return source, err
}
