package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/db"
)

const toolNameForgetMemory = "forget_memory"

// MemoryForgetTool lets the operator purge mistaken, typo-corrupted, or unwanted memories
// from active recall. Authoritative rows in episodic_memory and semantic_memory are marked
// memory_state = 'superseded' (never hard-deleted), while their derived memory_index and
// embeddings rows (plus matching session_messages embeddings when querying by text) are
// removed so semantic search stops resurfacing them.
type MemoryForgetTool struct {
	store *db.Store
}

// NewMemoryForgetTool constructs the operator-only memory forget/supersede tool.
func NewMemoryForgetTool(store *db.Store) *MemoryForgetTool {
	return &MemoryForgetTool{store: store}
}

func (t *MemoryForgetTool) Name() string { return toolNameForgetMemory }

func (t *MemoryForgetTool) Risk() RiskLevel { return RiskCaution }

func (t *MemoryForgetTool) Description() string {
	return "Supersede mistaken, outdated, or unwanted memories from active recall when explicitly instructed by the operator. Marks matching active episodic_memory and semantic_memory rows as superseded and removes their derived memory_index and embeddings entries so semantic search stops retrieving them. Requires either query (at least 3 characters) or explicit memory_ids, plus a brief reason. Use dry_run=true first if unsure how many records match."
}

func (t *MemoryForgetTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {
				"type": "string",
				"description": "Case-insensitive substring to match against active episodic_memory, semantic_memory, and session_messages embeddings (minimum 3 characters). Required if memory_ids is omitted."
			},
			"memory_ids": {
				"type": "array",
				"items": { "type": "string" },
				"description": "Explicit episodic_memory or semantic_memory IDs to supersede directly. Required if query is omitted."
			},
			"reason": {
				"type": "string",
				"description": "Concise operator-stated reason for forgetting these records (recorded in the audit log)."
			},
			"dry_run": {
				"type": "boolean",
				"description": "If true, preview matched records without modifying the database."
			},
			"max_matches": {
				"type": "integer",
				"description": "Maximum total memory rows allowed to be superseded in one call (default 10, max 25). Refuses to mutate if more rows match."
			}
		},
		"required": ["reason"]
	}`)
}

type forgetMemoryParams struct {
	Query      string   `json:"query"`
	MemoryIDs  []string `json:"memory_ids"`
	Reason     string   `json:"reason"`
	DryRun     bool     `json:"dry_run"`
	MaxMatches int      `json:"max_matches"`
}

type forgetMemoryMatch struct {
	Table   string `json:"table"`
	ID      string `json:"id"`
	Preview string `json:"preview"`
}

func (t *MemoryForgetTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if tctx == nil || tctx.Authority < core.AuthorityOperator {
		return nil, fmt.Errorf("forbidden: only the operator can forget or supersede memories")
	}
	if t.store == nil {
		return nil, core.NewError(core.ErrDatabase, "store is not available")
	}
	var in forgetMemoryParams
	if err := json.Unmarshal([]byte(params), &in); err != nil {
		return nil, fmt.Errorf("invalid forget_memory parameters: %w", err)
	}
	in.Query = strings.TrimSpace(in.Query)
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" {
		return nil, fmt.Errorf("reason is required")
	}
	var cleanIDs []string
	seenID := make(map[string]bool, len(in.MemoryIDs))
	for _, raw := range in.MemoryIDs {
		id := strings.TrimSpace(raw)
		if id != "" && !seenID[id] {
			seenID[id] = true
			cleanIDs = append(cleanIDs, id)
		}
	}
	if in.Query == "" && len(cleanIDs) == 0 {
		return nil, fmt.Errorf("either query or memory_ids is required")
	}
	if in.Query != "" && utf8.RuneCountInString(in.Query) < core.MinForgetMemoryQueryRunes {
		return nil, fmt.Errorf("query must be at least %d characters", core.MinForgetMemoryQueryRunes)
	}
	maxMatches := in.MaxMatches
	if maxMatches <= 0 {
		maxMatches = core.DefaultForgetMemoryMaxMatches
	}
	if maxMatches > core.MaxForgetMemoryMatches {
		maxMatches = core.MaxForgetMemoryMatches
	}

	episodicMatches, semanticMatches, msgEmbeddingIDs, err := t.findMatches(ctx, in.Query, cleanIDs, maxMatches+1)
	if err != nil {
		return nil, err
	}
	totalMemoryRows := len(episodicMatches) + len(semanticMatches)
	totalMatched := totalMemoryRows + len(msgEmbeddingIDs)
	if totalMatched > maxMatches {
		return nil, fmt.Errorf("refusing to forget: %d active records matched (%d memories, %d message embeddings; exceeds max_matches=%d); narrow query or pass explicit memory_ids", totalMatched, totalMemoryRows, len(msgEmbeddingIDs), maxMatches)
	}

	allMatches := make([]forgetMemoryMatch, 0, totalMemoryRows)
	allMatches = append(allMatches, episodicMatches...)
	allMatches = append(allMatches, semanticMatches...)

	if in.DryRun {
		out, _ := json.Marshal(map[string]any{
			"dry_run":                    true,
			"matched_memories":           len(allMatches),
			"matched_message_embeddings": len(msgEmbeddingIDs),
			"matches":                    allMatches,
		})
		return &Result{Output: string(out)}, nil
	}

	if totalMemoryRows == 0 && len(msgEmbeddingIDs) == 0 {
		out, _ := json.Marshal(map[string]any{
			"dry_run":             false,
			"episodic_superseded": 0,
			"semantic_superseded": 0,
			"index_removed":       0,
			"embeddings_removed":  0,
			"message":             "No active memories or embeddings matched.",
		})
		return &Result{Output: string(out)}, nil
	}

	epSup, semSup, idxDel, embDel, ftsDel, err := t.applySupersession(ctx, in.Reason, episodicMatches, semanticMatches, msgEmbeddingIDs)
	if err != nil {
		return nil, err
	}

	log.Info().
		Str("reason", in.Reason).
		Str("query", in.Query).
		Int64("episodic_superseded", epSup).
		Int64("semantic_superseded", semSup).
		Int64("index_removed", idxDel).
		Int64("embeddings_removed", embDel).
		Int64("fts_removed", ftsDel).
		Msg("forget_memory: operator superseded recall records")

	out, _ := json.Marshal(map[string]any{
		"dry_run":             false,
		"reason":              in.Reason,
		"episodic_superseded": epSup,
		"semantic_superseded": semSup,
		"index_removed":       idxDel,
		"embeddings_removed":  embDel,
		"fts_removed":         ftsDel,
		"superseded":          allMatches,
	})
	return &Result{Output: string(out)}, nil
}

func (t *MemoryForgetTool) findMatches(ctx context.Context, query string, ids []string, limit int) (episodic, semantic []forgetMemoryMatch, msgEmbeddingIDs []string, err error) {
	seenEp := make(map[string]bool)
	seenSem := make(map[string]bool)

	if len(ids) > 0 {
		ph := placeholders(len(ids))
		args := stringSliceToAny(ids)
		rows, qerr := t.store.QueryContext(ctx,
			`SELECT id, substr(content, 1, 140) FROM episodic_memory WHERE memory_state IN ('active', 'promoted') AND id IN (`+ph+`)`, args...)
		if qerr != nil {
			return nil, nil, nil, fmt.Errorf("query episodic_memory by id: %w", qerr)
		}
		for rows.Next() {
			var id, prev string
			if rows.Scan(&id, &prev) == nil && !seenEp[id] {
				seenEp[id] = true
				episodic = append(episodic, forgetMemoryMatch{Table: "episodic_memory", ID: id, Preview: prev})
			}
		}
		_ = rows.Close()

		rows, qerr = t.store.QueryContext(ctx,
			`SELECT id, substr(value, 1, 140) FROM semantic_memory WHERE memory_state = 'active' AND id IN (`+ph+`)`, args...)
		if qerr != nil {
			return nil, nil, nil, fmt.Errorf("query semantic_memory by id: %w", qerr)
		}
		for rows.Next() {
			var id, prev string
			if rows.Scan(&id, &prev) == nil && !seenSem[id] {
				seenSem[id] = true
				semantic = append(semantic, forgetMemoryMatch{Table: "semantic_memory", ID: id, Preview: prev})
			}
		}
		_ = rows.Close()
	}

	if query != "" {
		like := "%" + escapeLike(strings.ToLower(query)) + "%"
		rows, qerr := t.store.QueryContext(ctx,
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
				episodic = append(episodic, forgetMemoryMatch{Table: "episodic_memory", ID: id, Preview: prev})
			}
		}
		_ = rows.Close()

		rows, qerr = t.store.QueryContext(ctx,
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
				semantic = append(semantic, forgetMemoryMatch{Table: "semantic_memory", ID: id, Preview: prev})
			}
		}
		_ = rows.Close()

		rows, qerr = t.store.QueryContext(ctx,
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

func (t *MemoryForgetTool) applySupersession(ctx context.Context, reason string, episodic, semantic []forgetMemoryMatch, msgEmbeddingIDs []string) (epSup, semSup, idxDel, embDel, ftsDel int64, err error) {
	stateReason := "operator forget: " + reason
	err = t.store.InTx(ctx, func(tx *sql.Tx) error {
		deleteDerived := func(table string, ids []string) error {
			if len(ids) == 0 {
				return nil
			}
			ph := placeholders(len(ids))
			args := make([]any, 0, len(ids)+1)
			args = append(args, table)
			args = append(args, stringSliceToAny(ids)...)

			res, execErr := tx.ExecContext(ctx, `DELETE FROM memory_index WHERE source_table = ? AND source_id IN (`+ph+`)`, args...)
			if execErr != nil {
				return fmt.Errorf("delete memory_index (%s): %w", table, execErr)
			}
			n, _ := res.RowsAffected()
			idxDel += n

			res, execErr = tx.ExecContext(ctx, `DELETE FROM embeddings WHERE source_table = ? AND source_id IN (`+ph+`)`, args...)
			if execErr != nil {
				return fmt.Errorf("delete source embeddings (%s): %w", table, execErr)
			}
			n, _ = res.RowsAffected()
			embDel += n

			res, execErr = tx.ExecContext(ctx, `DELETE FROM memory_fts WHERE source_table = ? AND source_id IN (`+ph+`)`, args...)
			if execErr != nil {
				return fmt.Errorf("delete memory_fts (%s): %w", table, execErr)
			}
			n, _ = res.RowsAffected()
			ftsDel += n
			return nil
		}

		if len(episodic) > 0 {
			ids := matchIDs(episodic)
			args := make([]any, 0, len(ids)+1)
			args = append(args, stateReason)
			args = append(args, stringSliceToAny(ids)...)
			res, execErr := tx.ExecContext(ctx,
				`UPDATE episodic_memory SET memory_state = 'superseded', state_reason = ? WHERE id IN (`+placeholders(len(ids))+`)`,
				args...)
			if execErr != nil {
				return fmt.Errorf("supersede episodic_memory: %w", execErr)
			}
			epSup, _ = res.RowsAffected()
			if execErr := deleteDerived("episodic_memory", ids); execErr != nil {
				return execErr
			}
		}
		if len(semantic) > 0 {
			ids := matchIDs(semantic)
			args := make([]any, 0, len(ids)+1)
			args = append(args, stateReason)
			args = append(args, stringSliceToAny(ids)...)
			res, execErr := tx.ExecContext(ctx,
				`UPDATE semantic_memory SET memory_state = 'superseded', state_reason = ? WHERE id IN (`+placeholders(len(ids))+`)`,
				args...)
			if execErr != nil {
				return fmt.Errorf("supersede semantic_memory: %w", execErr)
			}
			semSup, _ = res.RowsAffected()
			if execErr := deleteDerived("semantic_memory", ids); execErr != nil {
				return execErr
			}
		}
		if len(msgEmbeddingIDs) > 0 {
			res, execErr := tx.ExecContext(ctx,
				`DELETE FROM embeddings WHERE id IN (`+placeholders(len(msgEmbeddingIDs))+`)`,
				stringSliceToAny(msgEmbeddingIDs)...)
			if execErr != nil {
				return fmt.Errorf("delete message embeddings: %w", execErr)
			}
			n, _ := res.RowsAffected()
			embDel += n
		}
		return nil
	})
	return epSup, semSup, idxDel, embDel, ftsDel, err
}

func matchIDs(matches []forgetMemoryMatch) []string {
	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = m.ID
	}
	return out
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}

func stringSliceToAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}
