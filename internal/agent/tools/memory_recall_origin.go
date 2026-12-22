package tools

import (
	"context"
	"encoding/json"
	"strings"

	"kopos/internal/db"
)

// RecalledMemoryOrigin identifies where a recalled memory row came from so
// turn_diagnostic_events can prove whether a recall returned a row from another
// turn or benchmark run (#235).
type RecalledMemoryOrigin struct {
	MemoryID        string `json:"memory_id"`
	SourceTable     string `json:"source_table"`
	SourceTurnID    string `json:"source_turn_id,omitempty"`
	SourceSessionID string `json:"source_session_id,omitempty"`
}

// memoryOrigin holds the resolved session/turn/scope metadata for one memory row.
type memoryOrigin struct {
	sessionID string
	turnID    string
	scopeKey  string
}

// isBenchmarkRecallTurn reports whether tctx belongs to a benchmark exercise turn.
func isBenchmarkRecallTurn(tctx *Context) bool {
	return tctx != nil && strings.EqualFold(strings.TrimSpace(tctx.Channel), "benchmark")
}

// backfillMemoryOrigins resolves the origin session, turn id, and session scope_key
// for each recalled memory row. Best-effort: rows without a recorded session link
// (for example hand-seeded fixtures or legacy entries) simply leave their origin
// fields empty and are never dropped.
func backfillMemoryOrigins(ctx context.Context, store *db.Store, results []memResult) {
	if store == nil || len(results) == 0 {
		return
	}
	byTable := make(map[string][]int)
	for i, r := range results {
		if r.SourceID == "" {
			continue
		}
		byTable[r.SourceTable] = append(byTable[r.SourceTable], i)
	}
	for table, idxs := range byTable {
		ids := make([]string, 0, len(idxs))
		seen := make(map[string]struct{}, len(idxs))
		for _, idx := range idxs {
			id := results[idx].SourceID
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
		origins := lookupTableOrigins(ctx, store, table, ids)
		for _, idx := range idxs {
			if orig, ok := origins[results[idx].SourceID]; ok {
				results[idx].SourceSessionID = orig.sessionID
				results[idx].SourceTurnID = orig.turnID
				results[idx].sourceScopeKey = orig.scopeKey
			}
		}
	}
}

func lookupTableOrigins(ctx context.Context, store *db.Store, table string, ids []string) map[string]memoryOrigin {
	if len(ids) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	var query string
	switch table {
	case memTableEpisodic, "episodic":
		query = `SELECT l.episodic_id, l.session_id, COALESCE(s.scope_key, ''),
		                COALESCE((SELECT t.id FROM turns t WHERE t.session_id = l.session_id ORDER BY t.created_at DESC, t.rowid DESC LIMIT 1), '')
		           FROM episode_summary_log l
		           LEFT JOIN sessions s ON s.id = l.session_id
		          WHERE l.episodic_id IN (` + placeholders + `)`
	case memTableSemantic, "semantic":
		query = `SELECT kf.semantic_id, m.session_id, COALESCE(s.scope_key, ''),
		                COALESCE((SELECT t.id FROM turns t WHERE t.session_id = m.session_id ORDER BY t.created_at DESC, t.rowid DESC LIMIT 1), '')
		           FROM knowledge_facts kf
		           JOIN session_messages m ON m.id = kf.source_id
		           LEFT JOIN sessions s ON s.id = m.session_id
		          WHERE kf.semantic_id IN (` + placeholders + `)`
	case memTableKnowledge:
		query = `SELECT kf.id, m.session_id, COALESCE(s.scope_key, ''),
		                COALESCE((SELECT t.id FROM turns t WHERE t.session_id = m.session_id ORDER BY t.created_at DESC, t.rowid DESC LIMIT 1), '')
		           FROM knowledge_facts kf
		           JOIN session_messages m ON m.id = kf.source_id
		           LEFT JOIN sessions s ON s.id = m.session_id
		          WHERE kf.id IN (` + placeholders + `)`
	case memTableWorking:
		query = `SELECT w.id, COALESCE(w.session_id, ''), COALESCE(s.scope_key, ''),
		                COALESCE((SELECT t.id FROM turns t WHERE t.session_id = w.session_id ORDER BY t.created_at DESC, t.rowid DESC LIMIT 1), '')
		           FROM working_memory w
		           LEFT JOIN sessions s ON s.id = w.session_id
		          WHERE w.id IN (` + placeholders + `)`
	default:
		return nil
	}
	rows, err := store.QueryContext(ctx, query, args...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]memoryOrigin, len(ids))
	for rows.Next() {
		var id string
		var orig memoryOrigin
		if rows.Scan(&id, &orig.sessionID, &orig.scopeKey, &orig.turnID) == nil {
			out[id] = orig
		}
	}
	return out
}

// filterBenchmarkOrigins drops any recalled row whose origin session is a benchmark
// session when the current turn is itself a benchmark turn (unless it came from the
// exact same session). Non-benchmark / fixture memories are preserved untouched.
func filterBenchmarkOrigins(results []memResult, tctx *Context) []memResult {
	if !isBenchmarkRecallTurn(tctx) || len(results) == 0 {
		return results
	}
	curSession := ""
	if tctx != nil {
		curSession = strings.TrimSpace(tctx.SessionID)
	}
	out := make([]memResult, 0, len(results))
	for _, r := range results {
		if db.IsBenchmarkScopeKey(r.sourceScopeKey) && (curSession == "" || r.SourceSessionID != curSession) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ParseRecalledMemoryOrigins extracts the recalled memory origins carried on a
// recall_memory Result.Metadata payload (both single-query and batched recall).
func ParseRecalledMemoryOrigins(meta json.RawMessage) []RecalledMemoryOrigin {
	if len(meta) == 0 {
		return nil
	}
	var single struct {
		Recalled []RecalledMemoryOrigin `json:"recalled_memories"`
	}
	if json.Unmarshal(meta, &single) == nil && len(single.Recalled) > 0 {
		return single.Recalled
	}
	var batch struct {
		Batch []struct {
			Facts json.RawMessage `json:"facts"`
		} `json:"batch"`
	}
	if json.Unmarshal(meta, &batch) != nil || len(batch.Batch) == 0 {
		return nil
	}
	var out []RecalledMemoryOrigin
	for _, entry := range batch.Batch {
		var sub struct {
			Recalled []RecalledMemoryOrigin `json:"recalled_memories"`
		}
		if json.Unmarshal(entry.Facts, &sub) == nil {
			out = append(out, sub.Recalled...)
		}
	}
	return out
}
