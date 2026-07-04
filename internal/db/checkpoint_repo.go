package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// CheckpointRecord is the full persisted checkpoint shape used by the live
// pipeline path.
type CheckpointRecord struct {
	SessionID          string
	MemorySummaryHash  string
	MemorySummary      string
	ActiveTasks        string
	ConversationDigest string
	TurnCount          int
}

// CheckpointRepository handles context checkpoint persistence.
type CheckpointRepository struct {
	q Querier
}

// NewCheckpointRepository creates a checkpoint repository.
func NewCheckpointRepository(q Querier) *CheckpointRepository {
	return &CheckpointRepository{q: q}
}

// SaveCheckpoint inserts a new context checkpoint for a session.
// The data parameter is stored in the memory_summary column.
func (r *CheckpointRepository) SaveCheckpoint(ctx context.Context, sessionID, data string) error {
	return r.SaveRecord(ctx, CheckpointRecord{
		SessionID:     sessionID,
		MemorySummary: data,
	})
}

// SaveRecord inserts a full context checkpoint row for a session.
func (r *CheckpointRepository) SaveRecord(ctx context.Context, rec CheckpointRecord) error {
	id := fmt.Sprintf("ckpt-%d", time.Now().UnixNano())
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO context_checkpoints
		     (id, session_id, system_prompt_hash, memory_summary, active_tasks, conversation_digest, turn_count)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id,
		rec.SessionID,
		rec.MemorySummaryHash,
		rec.MemorySummary,
		nullIfEmptyCheckpoint(rec.ActiveTasks),
		nullIfEmptyCheckpoint(rec.ConversationDigest),
		rec.TurnCount,
	)
	return err
}

// LoadLatestRecord returns the latest full checkpoint row for a session.
func (r *CheckpointRepository) LoadLatestRecord(ctx context.Context, sessionID string) (*CheckpointRecord, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT session_id,
		        system_prompt_hash,
		        memory_summary,
		        active_tasks,
		        conversation_digest,
		        turn_count
		   FROM context_checkpoints
		  WHERE session_id = ?
		  ORDER BY created_at DESC, rowid DESC
		  LIMIT 1`,
		sessionID,
	)
	var rec CheckpointRecord
	var activeTasks, digest sql.NullString
	err := row.Scan(
		&rec.SessionID,
		&rec.MemorySummaryHash,
		&rec.MemorySummary,
		&activeTasks,
		&digest,
		&rec.TurnCount,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.ActiveTasks = activeTasks.String
	rec.ConversationDigest = digest.String
	return &rec, nil
}

// LoadCheckpoint returns the latest checkpoint data (memory_summary) for a session.
func (r *CheckpointRepository) LoadCheckpoint(ctx context.Context, sessionID string) (string, error) {
	rec, err := r.LoadLatestRecord(ctx, sessionID)
	if rec == nil || errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return rec.MemorySummary, nil
}

// DeleteOld deletes old checkpoints, keeping only the most recent keepCount per session.
func (r *CheckpointRepository) DeleteOld(ctx context.Context, keepCount int) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`DELETE FROM context_checkpoints WHERE id IN (
		   SELECT c1.id FROM context_checkpoints c1
		   WHERE (SELECT COUNT(*) FROM context_checkpoints c2
		          WHERE c2.session_id = c1.session_id
		            AND (c2.created_at > c1.created_at
		                 OR (c2.created_at = c1.created_at AND c2.rowid >= c1.rowid))) > ?
		 )`,
		keepCount,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func nullIfEmptyCheckpoint(s string) any {
	if s == "" {
		return nil
	}
	return s
}
