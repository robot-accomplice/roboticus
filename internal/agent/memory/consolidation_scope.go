// consolidation_scope.go keeps the memory scope boundary through consolidation. Consolidation
// rewrites memory: it merges duplicates, promotes episodes into new semantic rows and deletes
// rows. Each rewrite must keep scope tags correct, or a row one principal owns becomes readable
// by another. Code organization: part of package memory, companion to consolidation_phases*.go.
package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"

	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/rs/zerolog/log"
)

// errScopeSlotTaken means the (category, key) semantic slot holds a row with a different scope
// set. Promotion must not write onto it.
var errScopeSlotTaken = errors.New("semantic slot belongs to a different scope set")

// scopeSetsFor returns the scope set of each row, keyed by row id. A row with no tags is absent.
func scopeSetsFor(ctx context.Context, store *db.Store, layer string, ids []string) (map[string][]db.Scope, error) {
	refs := make([]db.MemoryRef, len(ids))
	for i, id := range ids {
		refs[i] = db.MemoryRef{Layer: layer, ID: id}
	}
	byRef, err := db.NewMemoryScopeRepository(store).ScopesForRefs(ctx, refs)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]db.Scope, len(byRef))
	for ref, scopes := range byRef {
		out[ref.ID] = scopes
	}
	return out, nil
}

// scopedSemanticKey is the promotion key for content under a scope set. An unscoped set keeps the
// plain semanticKey, so existing keys do not change. A scoped set adds a hash of the set, so the
// same text promoted for two principals gets two rows and the upsert cannot merge them.
func scopedSemanticKey(content string, scopes []db.Scope) string {
	base := semanticKey(content)
	if len(scopes) == 0 {
		return base
	}
	h := fnv.New32a()
	h.Write([]byte(db.ScopeKey(scopes)))
	return fmt.Sprintf("%s@%08x", base, h.Sum32())
}

// episodicLayer is the memory_scope layer name of the episodic tier.
const episodicLayer = "episodic_memory"

// semanticLayer is the memory_scope layer name of the semantic tier.
const semanticLayer = "semantic_memory"

// upsertPromotedSemantic writes the promoted semantic row and copies the scope set onto it in one
// transaction, so no commit leaves a scoped fact without its tags. It returns the number of scope
// rows written. It returns errScopeSlotTaken, and writes nothing, when the slot already holds a
// row with a different scope set. The row id is resolved after the upsert because ON CONFLICT may
// update an existing row and keep its id.
func upsertPromotedSemantic(ctx context.Context, store *db.Store, category, key, value string, scopes []db.Scope) (int, error) {
	copied := 0
	err := store.InTx(ctx, func(tx *sql.Tx) error {
		var existing string
		switch err := tx.QueryRowContext(ctx,
			`SELECT id FROM semantic_memory WHERE category = ? AND key = ?`, category, key).Scan(&existing); {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return core.WrapError(core.ErrDatabase, "promotion slot lookup", err)
		default:
			have, err := rowScopes(ctx, tx, semanticLayer, existing)
			if err != nil {
				return err
			}
			if db.ScopeKey(have) != db.ScopeKey(scopes) {
				return errScopeSlotTaken
			}
		}
		// value = excluded.value: a colliding fact's value must not be dropped (see the caller).
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, state_reason)
			 VALUES (?, ?, ?, ?, 0.7, 'active', 'promoted from episodic')
			 ON CONFLICT(category, key) DO UPDATE SET
			   value = excluded.value,
			   confidence = MAX(confidence, 0.7),
			   updated_at = datetime('now')`,
			db.NewID(), category, key, value); err != nil {
			return core.WrapError(core.ErrDatabase, "promotion upsert", err)
		}
		if len(scopes) == 0 {
			return nil
		}
		var id string
		if err := tx.QueryRowContext(ctx,
			`SELECT id FROM semantic_memory WHERE category = ? AND key = ?`, category, key).Scan(&id); err != nil {
			return core.WrapError(core.ErrDatabase, "promotion id lookup", err)
		}
		for _, s := range scopes {
			res, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO memory_scope (memory_layer, memory_row_id, scope_kind, scope_id) VALUES (?, ?, ?, ?)`,
				semanticLayer, id, s.Kind, s.ID)
			if err != nil {
				return core.WrapError(core.ErrDatabase, "promotion scope copy", err)
			}
			n, _ := res.RowsAffected()
			copied += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return copied, nil
}

// rowScopes reads one row's scope set inside a transaction.
func rowScopes(ctx context.Context, tx *sql.Tx, layer, id string) ([]db.Scope, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT scope_kind, scope_id FROM memory_scope WHERE memory_layer = ? AND memory_row_id = ?`, layer, id)
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "row scopes", err)
	}
	defer func() { _ = rows.Close() }()
	var out []db.Scope
	for rows.Next() {
		var s db.Scope
		if err := rows.Scan(&s.Kind, &s.ID); err != nil {
			return nil, core.WrapError(core.ErrDatabase, "scan row scopes", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// phaseOrphanCleanup deletes orphaned derived rows and returns the count.
func (p *ConsolidationPipeline) phaseOrphanCleanup(ctx context.Context, store *db.Store) int {
	total, _ := p.orphanCleanup(ctx, store)
	return total
}

// orphanCleanup runs the orphan phase, then sweeps scope tags of rows that no longer exist. The
// sweep runs last because the phase itself deletes working memory, and it runs even when the phase
// stops early. It returns the whole count and the part that is scope rows.
func (p *ConsolidationPipeline) orphanCleanup(ctx context.Context, store *db.Store) (total, scopesSwept int) {
	total = p.orphanCleanupRows(ctx, store)
	scopesSwept = sweepOrphanScopes(ctx, store)
	return total + scopesSwept, scopesSwept
}

// sweepOrphanScopes deletes memory_scope rows whose memory row is gone. Layer names come from the
// fixed db.MemoryScopeLayers list, never from data, so they are safe in the statement.
func sweepOrphanScopes(ctx context.Context, store *db.Store) int {
	swept := 0
	for _, layer := range db.MemoryScopeLayers {
		res, err := store.ExecContext(ctx,
			`DELETE FROM memory_scope WHERE memory_layer = ? AND memory_row_id NOT IN (SELECT id FROM `+layer+`)`, layer)
		if err != nil {
			log.Warn().Err(err).Str("layer", layer).Msg("consolidation: orphan scope sweep failed")
			continue
		}
		n, _ := res.RowsAffected()
		swept += int(n)
	}
	return swept
}

// dedupScopeKeys returns the scope-set key of each dedup candidate, keyed by row id. Rows with no
// tags have the empty key, so unscoped rows still dedup against each other.
func dedupScopeKeys(ctx context.Context, store *db.Store, tier string, entries []dedupEntry) (map[string]string, error) {
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.id
	}
	sets, err := scopeSetsFor(ctx, store, tier+"_memory", ids)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]string, len(sets))
	for id, scopes := range sets {
		keys[id] = db.ScopeKey(scopes)
	}
	return keys, nil
}
