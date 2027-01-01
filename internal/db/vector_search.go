package db

import (
	"context"
	"sort"
	"strings"

	"roboticus/internal/vecmath"
)

// WHY. Candidate C3 of the memory search bake-off (docs/decisions/2026-12-09-memory-search.md):
// find memory rows by meaning. It compares the query vector with every stored vector of the same
// embedding version (KOP-417: another version is another vector space) and keeps the top limit.
// Only rows retrieval may show are compared: active and promoted episodes, active semantic facts.
// VectorSearch reads every vector from the row store; the vector index (internal/db/vecstore) is the
// fast path and uses VectorEligibility, so both paths return the same rows.

// vectorStateSQL is the memory-state part of the rows the vector leg may return, over embeddings e.
const vectorStateSQL = `((e.source_table = 'episodic_memory' AND e.source_id IN
		           (SELECT id FROM episodic_memory WHERE memory_state IN ('active', 'promoted')))
		      OR (e.source_table = 'semantic_memory' AND e.source_id IN
		           (SELECT id FROM semantic_memory WHERE memory_state = 'active')))`

// VectorSearch returns the stored rows nearest to queryVec by cosine, best first, restricted to
// rows that carry every scope in filters. Similarity and Cosine hold the cosine; FTSScore is 0.
// It ranks only the rows of pool (SearchPool).
func VectorSearch(ctx context.Context, store *Store, queryVec []float32, version string, limit int, filters []Scope, pool SearchPool) []VectorSearchResult {
	if limit <= 0 || len(queryVec) == 0 || version == "" {
		return nil
	}
	scopeSQL, scopeArgs := ScopeFilterClauseCol("e.source_table", "e.source_id", filters)
	layerSQL, layerArgs := PoolFilterClause("e.source_table", "e.source_id", pool)
	scopeSQL, scopeArgs = layerSQL+scopeSQL, append(layerArgs, scopeArgs...)
	rows, err := store.QueryContext(ctx,
		`SELECT e.source_table, e.source_id, COALESCE(e.content_preview, ''), e.embedding_blob
		   FROM embeddings e
		  WHERE e.embedding_version = ? AND e.embedding_blob IS NOT NULL
		    AND `+vectorStateSQL+scopeSQL,
		append([]any{version}, scopeArgs...)...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	var results []VectorSearchResult
	for rows.Next() {
		var table, id, preview string
		var blob []byte
		if rows.Scan(&table, &id, &preview, &blob) != nil {
			continue
		}
		vec := BlobToEmbedding(blob)
		if len(vec) != len(queryVec) {
			continue
		}
		cos := vecmath.CosineSimilarity(queryVec, vec)
		results = append(results, VectorSearchResult{
			SourceTable: table, SourceID: id, ContentPreview: preview, Similarity: cos, Cosine: cos,
		})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Cosine > results[j].Cosine })
	if len(results) > limit {
		results = results[:limit]
	}
	return results
}

// VectorRowState is what VectorEligibility knows of one embedded row.
type VectorRowState struct {
	Eligible bool // the vector leg may return it: VectorSearch's rule
	Preview  string
}

// VectorEligibility says, for each of refs (Layer = source_table), whether its embedding of
// version still exists in the row store (present in the map) and whether the vector leg may
// return it under filters (Eligible): the rule VectorSearch applies.
func VectorEligibility(ctx context.Context, store *Store, version string, refs []MemoryRef, filters []Scope, pool SearchPool) (map[MemoryRef]VectorRowState, error) {
	out := make(map[MemoryRef]VectorRowState, len(refs))
	scopeSQL, scopeArgs := ScopeFilterClauseCol("e.source_table", "e.source_id", filters)
	poolSQL, poolArgs := PoolFilterClause("e.source_table", "e.source_id", pool)
	scopeSQL, scopeArgs = poolSQL+scopeSQL, append(poolArgs, scopeArgs...)
	for start := 0; start < len(refs); start += refBatchSize {
		batch := refs[start:min(start+refBatchSize, len(refs))]
		args := append([]any{}, scopeArgs...)
		args = append(args, version)
		for _, r := range batch {
			args = append(args, r.Layer, r.ID)
		}
		rows, err := store.QueryContext(ctx,
			`SELECT e.source_table, e.source_id, COALESCE(e.content_preview, ''),
			        CASE WHEN `+vectorStateSQL+scopeSQL+` THEN 1 ELSE 0 END
			   FROM embeddings e
			  WHERE e.embedding_version = ? AND e.embedding_blob IS NOT NULL
			    AND (e.source_table, e.source_id) IN (VALUES `+strings.TrimSuffix(strings.Repeat("(?, ?), ", len(batch)), ", ")+`)`,
			args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var ref MemoryRef
			var st VectorRowState
			var eligible int
			if err := rows.Scan(&ref.Layer, &ref.ID, &st.Preview, &eligible); err != nil {
				_ = rows.Close()
				return nil, err
			}
			st.Eligible = eligible == 1
			out[ref] = st
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// VectorRow is one embedding row of the row store, as the vector index copies it.
type VectorRow struct {
	RowID   int64
	Ref     MemoryRef // Layer = source_table
	Version string
	Vector  []float32
}

// VectorRowsAfter returns up to limit embedding rows with a rowid above after, in rowid order.
// Embeddings change only by delete and insert (a new rowid), so a watermark sees every new vector.
func VectorRowsAfter(ctx context.Context, store *Store, after int64, limit int) ([]VectorRow, error) {
	rows, err := store.QueryContext(ctx,
		`SELECT rowid, source_table, source_id, embedding_version, embedding_blob
		   FROM embeddings
		  WHERE rowid > ? AND embedding_blob IS NOT NULL AND embedding_version != ''
		  ORDER BY rowid LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []VectorRow
	for rows.Next() {
		var r VectorRow
		var blob []byte
		if err := rows.Scan(&r.RowID, &r.Ref.Layer, &r.Ref.ID, &r.Version, &blob); err != nil {
			return nil, err
		}
		r.Vector = BlobToEmbedding(blob)
		out = append(out, r)
	}
	return out, rows.Err()
}

// MaxEmbeddingRowID is the highest rowid of the embeddings table, 0 when it is empty.
func MaxEmbeddingRowID(ctx context.Context, store *Store) (int64, error) {
	var id int64
	err := store.QueryRowContext(ctx, `SELECT COALESCE(MAX(rowid), 0) FROM embeddings`).Scan(&id)
	return id, err
}
