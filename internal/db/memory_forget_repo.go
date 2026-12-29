package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// ForgetMemoryMatch is one active episodic_memory or semantic_memory row matched
// by operator forget_memory criteria.
type ForgetMemoryMatch struct {
	Table   string `json:"table"`
	ID      string `json:"id"`
	Preview string `json:"preview"`
}

// ForgetMemoryCounts reports rows updated or removed by ApplyForgetMemorySupersession.
type ForgetMemoryCounts struct {
	EpisodicSuperseded int64
	SemanticSuperseded int64
	IndexRemoved       int64
	EmbeddingsRemoved  int64
	FTSRemoved         int64
}

// FindActiveSessionIDByScope returns the newest active session ID for (agentID, scopeKey),
// or "" if none exists.
func (s *Store) FindActiveSessionIDByScope(ctx context.Context, agentID, scopeKey string) (string, error) {
	if s == nil {
		return "", nil
	}
	var sessionID string
	err := s.QueryRowContext(ctx,
		`SELECT id FROM sessions WHERE agent_id = ? AND scope_key = ? AND status = 'active'
		 ORDER BY created_at DESC LIMIT 1`,
		agentID, scopeKey,
	).Scan(&sessionID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(sessionID), nil
}

// FindForgetMemoryMatches locates active episodic/semantic rows and session_messages
// embeddings matching query and/or explicit IDs, up to limit per table.
func (s *Store) FindForgetMemoryMatches(ctx context.Context, query string, ids []string, limit int) (episodic, semantic []ForgetMemoryMatch, msgEmbeddingIDs []string, err error) {
	seenEp := make(map[string]bool)
	seenSem := make(map[string]bool)

	if len(ids) > 0 {
		ph := sqlPlaceholders(len(ids))
		args := stringsToAny(ids)
		rows, qerr := s.QueryContext(ctx,
			`SELECT id, substr(content, 1, 140) FROM episodic_memory WHERE memory_state IN ('active', 'promoted') AND id IN (`+ph+`)`, args...)
		if qerr != nil {
			return nil, nil, nil, fmt.Errorf("query episodic_memory by id: %w", qerr)
		}
		for rows.Next() {
			var id, prev string
			if rows.Scan(&id, &prev) == nil && !seenEp[id] {
				seenEp[id] = true
				episodic = append(episodic, ForgetMemoryMatch{Table: "episodic_memory", ID: id, Preview: prev})
			}
		}
		_ = rows.Close()

		rows, qerr = s.QueryContext(ctx,
			`SELECT id, substr(value, 1, 140) FROM semantic_memory WHERE memory_state = 'active' AND id IN (`+ph+`)`, args...)
		if qerr != nil {
			return nil, nil, nil, fmt.Errorf("query semantic_memory by id: %w", qerr)
		}
		for rows.Next() {
			var id, prev string
			if rows.Scan(&id, &prev) == nil && !seenSem[id] {
				seenSem[id] = true
				semantic = append(semantic, ForgetMemoryMatch{Table: "semantic_memory", ID: id, Preview: prev})
			}
		}
		_ = rows.Close()
	}

	if query != "" {
		like := "%" + escapeForgetLike(strings.ToLower(query)) + "%"
		rows, qerr := s.QueryContext(ctx,
			`SELECT id, substr(content, 1, 140) FROM episodic_memory
			  WHERE memory_state IN ('active', 'promoted')
			    AND LOWER(content) LIKE ? ESCAPE '\'
			  LIMIT ?`, like, limit)
		if qerr != nil {
			return nil, nil, nil, fmt.Errorf("query episodic_memory: %w", qerr)
		}
		for rows.Next() {
			var id, prev string
			if rows.Scan(&id, &prev) == nil && !seenEp[id] {
				seenEp[id] = true
				episodic = append(episodic, ForgetMemoryMatch{Table: "episodic_memory", ID: id, Preview: prev})
			}
		}
		_ = rows.Close()

		rows, qerr = s.QueryContext(ctx,
			`SELECT id, substr(value, 1, 140) FROM semantic_memory
			  WHERE memory_state = 'active'
			    AND (LOWER(value) LIKE ? ESCAPE '\' OR LOWER(key) LIKE ? ESCAPE '\')
			  LIMIT ?`, like, like, limit)
		if qerr != nil {
			return nil, nil, nil, fmt.Errorf("query semantic_memory: %w", qerr)
		}
		for rows.Next() {
			var id, prev string
			if rows.Scan(&id, &prev) == nil && !seenSem[id] {
				seenSem[id] = true
				semantic = append(semantic, ForgetMemoryMatch{Table: "semantic_memory", ID: id, Preview: prev})
			}
		}
		_ = rows.Close()

		rows, qerr = s.QueryContext(ctx,
			`SELECT id FROM embeddings
			  WHERE source_table = 'session_messages'
			    AND LOWER(content_preview) LIKE ? ESCAPE '\'
			  LIMIT ?`, like, limit)
		if qerr != nil {
			return nil, nil, nil, fmt.Errorf("query session_messages embeddings: %w", qerr)
		}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				msgEmbeddingIDs = append(msgEmbeddingIDs, id)
			}
		}
		_ = rows.Close()
	}

	return episodic, semantic, msgEmbeddingIDs, nil
}

// ApplyForgetMemorySupersession marks matched episodic/semantic rows superseded
// with an operator forget state_reason and removes their derived memory_index,
// embeddings, and memory_fts rows in a single transaction.
func (s *Store) ApplyForgetMemorySupersession(ctx context.Context, reason string, episodic, semantic []ForgetMemoryMatch, msgEmbeddingIDs []string) (ForgetMemoryCounts, error) {
	var counts ForgetMemoryCounts
	stateReason := "operator forget: " + reason
	err := s.InTx(ctx, func(tx *sql.Tx) error {
		deleteDerived := func(table string, ids []string) error {
			if len(ids) == 0 {
				return nil
			}
			ph := sqlPlaceholders(len(ids))
			args := make([]any, 0, len(ids)+1)
			args = append(args, table)
			args = append(args, stringsToAny(ids)...)

			res, execErr := tx.ExecContext(ctx, `DELETE FROM memory_index WHERE source_table = ? AND source_id IN (`+ph+`)`, args...)
			if execErr != nil {
				return fmt.Errorf("delete memory_index (%s): %w", table, execErr)
			}
			n, _ := res.RowsAffected()
			counts.IndexRemoved += n

			res, execErr = tx.ExecContext(ctx, `DELETE FROM embeddings WHERE source_table = ? AND source_id IN (`+ph+`)`, args...)
			if execErr != nil {
				return fmt.Errorf("delete source embeddings (%s): %w", table, execErr)
			}
			n, _ = res.RowsAffected()
			counts.EmbeddingsRemoved += n

			res, execErr = tx.ExecContext(ctx, `DELETE FROM memory_fts WHERE source_table = ? AND source_id IN (`+ph+`)`, args...)
			if execErr != nil {
				return fmt.Errorf("delete memory_fts (%s): %w", table, execErr)
			}
			n, _ = res.RowsAffected()
			counts.FTSRemoved += n
			return nil
		}

		if len(episodic) > 0 {
			ids := forgetMatchIDs(episodic)
			args := make([]any, 0, len(ids)+1)
			args = append(args, stateReason)
			args = append(args, stringsToAny(ids)...)
			res, execErr := tx.ExecContext(ctx,
				`UPDATE episodic_memory SET memory_state = 'superseded', state_reason = ? WHERE id IN (`+sqlPlaceholders(len(ids))+`)`,
				args...)
			if execErr != nil {
				return fmt.Errorf("supersede episodic_memory: %w", execErr)
			}
			counts.EpisodicSuperseded, _ = res.RowsAffected()
			if execErr := deleteDerived("episodic_memory", ids); execErr != nil {
				return execErr
			}
		}
		if len(semantic) > 0 {
			ids := forgetMatchIDs(semantic)
			args := make([]any, 0, len(ids)+1)
			args = append(args, stateReason)
			args = append(args, stringsToAny(ids)...)
			res, execErr := tx.ExecContext(ctx,
				`UPDATE semantic_memory SET memory_state = 'superseded', state_reason = ? WHERE id IN (`+sqlPlaceholders(len(ids))+`)`,
				args...)
			if execErr != nil {
				return fmt.Errorf("supersede semantic_memory: %w", execErr)
			}
			counts.SemanticSuperseded, _ = res.RowsAffected()
			if execErr := deleteDerived("semantic_memory", ids); execErr != nil {
				return execErr
			}
		}
		if len(msgEmbeddingIDs) > 0 {
			res, execErr := tx.ExecContext(ctx,
				`DELETE FROM embeddings WHERE id IN (`+sqlPlaceholders(len(msgEmbeddingIDs))+`)`,
				stringsToAny(msgEmbeddingIDs)...)
			if execErr != nil {
				return fmt.Errorf("delete message embeddings: %w", execErr)
			}
			n, _ := res.RowsAffected()
			counts.EmbeddingsRemoved += n
		}
		return nil
	})
	return counts, err
}

func forgetMatchIDs(matches []ForgetMemoryMatch) []string {
	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = m.ID
	}
	return out
}

func sqlPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}

func stringsToAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func escapeForgetLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
