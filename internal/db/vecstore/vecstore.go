// Package vecstore is the vector index of memory retrieval: candidate C10 of the memory search
// bake-off (docs/decisions/2026-12-09-memory-search.md), chosen 2026-12-09. It holds a copy of
// the embedding vectors in an embedded DuckDB file and answers the C3 vector leg with an exact
// cosine scan.
//
// WHY. The row store (SQLite) reads every vector row on every search: 153 ms at one year of
// memory (31,740 rows), 65% of it page reads. DuckDB scans the same vectors in 33 ms and returns
// the same top 20 (overlap 1.000 on 117 cases). An approximate HNSW index was faster but lost
// up to 57% of the exact top 20, so the scan stays exact.
//
// The row store stays the source of truth. The index
//   - copies new vectors before each search, by the rowid watermark of the embeddings table
//     (embeddings change only by delete and insert, so every new vector has a higher rowid);
//   - asks the row store which of the nearest rows the vector leg may return
//     (db.VectorEligibility, the rule db.VectorSearch applies), and fetches more when too many
//     are not eligible, so memory state changes need no copy;
//   - deletes the rows whose embedding is gone when a search meets them.
//
// One process holds a DuckDB file at a time. A second process (a recall evaluation next to a
// running daemon) cannot open it and keeps the row store path, which returns the same rows.
package vecstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"roboticus/internal/db"
)

// FileName is the index file in the instance directory.
const FileName = "memory-vectors.duckdb"

const (
	// copyBatch is how many embedding rows one copy step reads from the row store.
	copyBatch = 2000
	// fetchFactor is how many nearest rows a search asks for per row it must return; it grows by
	// the same factor while too few of them are eligible.
	fetchFactor = 4
)

// ErrUnavailable is returned by Open in a build without cgo, where DuckDB cannot be linked.
var ErrUnavailable = errors.New("vector index unavailable: this build has no cgo, so no DuckDB")

// Index is the DuckDB vector index of one row store.
type Index struct {
	mu        sync.Mutex
	duck      *sql.DB
	store     *db.Store
	watermark int64        // highest embeddings rowid copied
	dims      map[int]bool // vector tables that exist, by dimension
	// Recovered is the error that made Open delete and rebuild the file; nil when it opened.
	Recovered error
}

// Stats is what one search did, for the retrieval trace.
type Stats struct {
	Copied  int   `json:"copied"`   // vectors copied from the row store before the search
	Rounds  int   `json:"rounds"`   // nearest-row fetches
	Fetched int   `json:"fetched"`  // nearest rows read in the last round
	Gone    int   `json:"gone"`     // rows deleted because their embedding no longer exists
	CopyUS  int64 `json:"copy_us"`  // time copying new vectors
	NearUS  int64 `json:"near_us"`  // time in the DuckDB scans
	CheckUS int64 `json:"check_us"` // time in the row-store eligibility checks
	Micros  int64 `json:"us"`
}

// Open opens or creates the index file at path for store. storeID names the row store (its
// path); an index made for another store, or a store whose embeddings rowids went backwards (a
// restored copy), is rebuilt from empty.
func Open(ctx context.Context, path string, store *db.Store, storeID string) (*Index, error) {
	if driverName == "" {
		return nil, ErrUnavailable
	}
	ix, err := openFile(ctx, path, store, storeID)
	if err != nil && !isLockConflict(err) {
		// The file is a derived copy: one that cannot open (corrupt, another DuckDB version) is
		// deleted and rebuilt from the row store, once. A file another process holds is left alone.
		_ = os.Remove(path)
		_ = os.Remove(path + ".wal")
		var retryErr error
		if ix, retryErr = openFile(ctx, path, store, storeID); retryErr == nil {
			ix.Recovered = err
		}
		err = retryErr
	}
	if err != nil {
		return nil, fmt.Errorf("vector index %s: %w", path, err)
	}
	// Copy at open, so the first search of a new or behind index does not pay for the copy.
	if _, err := ix.copyNew(ctx); err != nil {
		_ = ix.duck.Close()
		return nil, fmt.Errorf("vector index %s: copy: %w", path, err)
	}
	return ix, nil
}

// openFile opens the DuckDB file and reads its state.
func openFile(ctx context.Context, path string, store *db.Store, storeID string) (*Index, error) {
	duck, err := sql.Open(driverName, path)
	if err != nil {
		return nil, err
	}
	duck.SetMaxOpenConns(1)
	ix := &Index{duck: duck, store: store, dims: map[int]bool{}}
	if err := ix.load(ctx, storeID); err != nil {
		_ = duck.Close()
		return nil, err
	}
	return ix, nil
}

// isLockConflict says another process holds the file (DuckDB allows one writer process).
func isLockConflict(err error) bool {
	return strings.Contains(err.Error(), "Could not set lock on file")
}

// Close releases the index file.
func (ix *Index) Close() error { return ix.duck.Close() }

func (ix *Index) load(ctx context.Context, storeID string) error {
	if _, err := ix.duck.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS meta (key VARCHAR PRIMARY KEY, value VARCHAR)`); err != nil {
		return err
	}
	meta := map[string]string{}
	rows, err := ix.duck.QueryContext(ctx, `SELECT key, value FROM meta`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			_ = rows.Close()
			return err
		}
		meta[k] = v
	}
	_ = rows.Close()
	var watermark int64
	_, _ = fmt.Sscan(meta["watermark"], &watermark)
	maxRow, err := db.MaxEmbeddingRowID(ctx, ix.store)
	if err != nil {
		return err
	}
	tables, err := ix.duck.QueryContext(ctx, `SELECT table_name FROM information_schema.tables WHERE table_name LIKE 'vec\_%' ESCAPE '\'`)
	if err != nil {
		return err
	}
	var names []string
	for tables.Next() {
		var n string
		if err := tables.Scan(&n); err != nil {
			_ = tables.Close()
			return err
		}
		names = append(names, n)
	}
	_ = tables.Close()
	if meta["store"] != storeID || watermark > maxRow {
		for _, n := range names {
			if _, err := ix.duck.ExecContext(ctx, `DROP TABLE `+n); err != nil {
				return err
			}
		}
		names, watermark = nil, 0
		if err := ix.setMeta(ctx, ix.duck, "store", storeID); err != nil {
			return err
		}
	}
	for _, n := range names {
		var d int
		if _, err := fmt.Sscanf(n, "vec_%d", &d); err == nil {
			ix.dims[d] = true
		}
	}
	ix.watermark = watermark
	return nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (ix *Index) setMeta(ctx context.Context, x execer, key, value string) error {
	_, err := x.ExecContext(ctx, `INSERT OR REPLACE INTO meta VALUES (?, ?)`, key, value)
	return err
}

// copyNew copies every embedding row added since the watermark.
func (ix *Index) copyNew(ctx context.Context) (int, error) {
	copied := 0
	for {
		rows, err := db.VectorRowsAfter(ctx, ix.store, ix.watermark, copyBatch)
		if err != nil || len(rows) == 0 {
			return copied, err
		}
		// Keep only the latest rowid per (dim, version, source_table, source_id) within this batch.
		type batchKey struct {
			dim     int
			version string
			ref     db.MemoryRef
		}
		latestIdx := make(map[batchKey]int, len(rows))
		for i, r := range rows {
			if len(r.Vector) == 0 {
				continue
			}
			latestIdx[batchKey{dim: len(r.Vector), version: r.Version, ref: r.Ref}] = i
		}

		tx, err := ix.duck.BeginTx(ctx, nil)
		if err != nil {
			return copied, err
		}
		createdInBatch := map[int]bool{}
		type dimVer struct {
			dim     int
			version string
		}
		toReplace := map[dimVer][]db.MemoryRef{}
		var toInsert []db.VectorRow
		for i, r := range rows {
			d := len(r.Vector)
			if d == 0 {
				continue
			}
			if latestIdx[batchKey{dim: d, version: r.Version, ref: r.Ref}] != i {
				continue
			}
			if !ix.dims[d] && !createdInBatch[d] {
				if _, err := tx.ExecContext(ctx, fmt.Sprintf(
					`CREATE TABLE IF NOT EXISTS vec_%d (source_table VARCHAR, source_id VARCHAR, version VARCHAR, embedding FLOAT[%d])`, d, d)); err != nil {
					_ = tx.Rollback()
					return copied, err
				}
				createdInBatch[d] = true
			}
			// Only pre-existing tables can hold an older vector for a re-embedded row.
			if ix.dims[d] {
				k := dimVer{dim: d, version: r.Version}
				toReplace[k] = append(toReplace[k], r.Ref)
			}
			toInsert = append(toInsert, r)
		}
		for k, refs := range toReplace {
			if err := deleteBatch(ctx, tx, k.dim, k.version, refs); err != nil {
				_ = tx.Rollback()
				return copied, err
			}
		}
		for _, r := range toInsert {
			d := len(r.Vector)
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`INSERT INTO vec_%d VALUES (?, ?, ?, ?::FLOAT[%d])`, d, d),
				r.Ref.Layer, r.Ref.ID, r.Version, r.Vector); err != nil {
				_ = tx.Rollback()
				return copied, err
			}
		}
		last := rows[len(rows)-1].RowID
		if err := ix.setMeta(ctx, tx, "watermark", fmt.Sprint(last)); err != nil {
			_ = tx.Rollback()
			return copied, err
		}
		if err := tx.Commit(); err != nil {
			return copied, err
		}
		for d := range createdInBatch {
			ix.dims[d] = true
		}
		ix.watermark = last
		copied += len(rows)
	}
}

// Sync copies any new embeddings from the row store into DuckDB ahead of interactive searches.
// Intended for background callers (e.g. after consolidation embedding backfill) so the next user
// turn does not pay the copy cost synchronously on the hot path.
func (ix *Index) Sync(ctx context.Context) (int, error) {
	if ix == nil {
		return 0, nil
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return ix.copyNew(ctx)
}

// Search returns the limit rows nearest to queryVec by cosine, best first, among the rows
// db.VectorSearch would compare: the same embedding version, eligible memory state, every scope
// in filters, the rows of pool (db.SearchPool). Similarity and Cosine hold the cosine.
func (ix *Index) Search(ctx context.Context, queryVec []float32, version string, limit int, filters []db.Scope, pool db.SearchPool) ([]db.VectorSearchResult, Stats, error) {
	start := time.Now()
	var st Stats
	if limit <= 0 || len(queryVec) == 0 || version == "" {
		return nil, st, nil
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	tc := time.Now()
	copied, err := ix.copyNew(ctx)
	st.CopyUS = time.Since(tc).Microseconds()
	st.Copied = copied
	if err != nil {
		return nil, st, fmt.Errorf("copy new vectors: %w", err)
	}
	d := len(queryVec)
	if !ix.dims[d] {
		st.Micros = time.Since(start).Microseconds()
		return nil, st, nil
	}
	for fetch := limit * fetchFactor; ; fetch *= fetchFactor {
		st.Rounds++
		t0 := time.Now()
		near, err := ix.nearest(ctx, queryVec, version, pool.Layer, fetch)
		if err != nil {
			return nil, st, err
		}
		st.NearUS += time.Since(t0).Microseconds()
		st.Fetched = len(near)
		refs := make([]db.MemoryRef, len(near))
		for i, n := range near {
			refs[i] = db.MemoryRef{Layer: n.SourceTable, ID: n.SourceID}
		}
		t1 := time.Now()
		states, err := db.VectorEligibility(ctx, ix.store, version, refs, filters, pool)
		st.CheckUS += time.Since(t1).Microseconds()
		if err != nil {
			return nil, st, fmt.Errorf("eligibility: %w", err)
		}
		var out []db.VectorSearchResult
		var gone []db.MemoryRef
		for i, n := range near {
			s, ok := states[refs[i]]
			if !ok {
				gone = append(gone, refs[i])
				continue
			}
			if s.Eligible && len(out) < limit {
				n.ContentPreview = s.Preview
				out = append(out, n)
			}
		}
		if err := ix.deleteGone(ctx, d, version, gone); err != nil {
			return nil, st, err
		}
		st.Gone += len(gone)
		// Done when enough rows are eligible or the table has no more rows to fetch.
		if len(out) >= limit || len(near) < fetch {
			st.Micros = time.Since(start).Microseconds()
			return out, st, nil
		}
	}
}

func (ix *Index) nearest(ctx context.Context, queryVec []float32, version, layer string, n int) ([]db.VectorSearchResult, error) {
	d := len(queryVec)
	layerSQL, layerArgs := db.PoolFilterClause("source_table", "source_id", db.SearchPool{Layer: layer})
	args := append(append([]any{queryVec, version}, layerArgs...), n)
	rows, err := ix.duck.QueryContext(ctx, fmt.Sprintf(
		`SELECT source_table, source_id, array_cosine_similarity(embedding, ?::FLOAT[%d]) AS cos
		   FROM vec_%d WHERE version = ?`+layerSQL+` ORDER BY cos DESC LIMIT ?`, d, d), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []db.VectorSearchResult
	for rows.Next() {
		var r db.VectorSearchResult
		var cos float32
		if err := rows.Scan(&r.SourceTable, &r.SourceID, &cos); err != nil {
			return nil, err
		}
		if math.IsNaN(float64(cos)) {
			continue
		}
		r.Cosine, r.Similarity = float64(cos), float64(cos)
		out = append(out, r)
	}
	return out, rows.Err()
}

const deleteBatchSize = 200

func deleteBatch(ctx context.Context, x execer, dim int, version string, refs []db.MemoryRef) error {
	for start := 0; start < len(refs); start += deleteBatchSize {
		chunk := refs[start:min(start+deleteBatchSize, len(refs))]
		args := make([]any, 0, 1+len(chunk)*2)
		args = append(args, version)
		for _, g := range chunk {
			args = append(args, g.Layer, g.ID)
		}
		placeholders := strings.TrimSuffix(strings.Repeat("(?, ?), ", len(chunk)), ", ")
		query := fmt.Sprintf(
			`DELETE FROM vec_%d WHERE version = ? AND (source_table, source_id) IN (VALUES %s)`,
			dim, placeholders,
		)
		if _, err := x.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

func (ix *Index) deleteGone(ctx context.Context, dim int, version string, gone []db.MemoryRef) error {
	if len(gone) == 0 {
		return nil
	}
	return deleteBatch(ctx, ix.duck, dim, version, gone)
}
