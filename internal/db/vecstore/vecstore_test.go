//go:build cgo

package vecstore

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

const testVersion = "v1"

func openIndex(t *testing.T, store *db.Store, path, storeID string) *Index {
	t.Helper()
	ix, err := Open(context.Background(), path, store, storeID)
	if errors.Is(err, ErrUnavailable) {
		t.Fatalf("this test needs a cgo build: the vector index is DuckDB (%v)", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	return ix
}

func addEpisode(t *testing.T, store *db.Store, id, state, version string, vec []float32) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT OR IGNORE INTO episodic_memory (id, classification, content, importance, memory_state) VALUES (?, 'fact', ?, 5, ?)`, id, id, state); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO embeddings (id, source_table, source_id, dimensions, content_preview, embedding_version, embedding_blob)
		 VALUES (?, 'episodic_memory', ?, ?, ?, ?, ?)`, "emb-"+id+"-"+version, id, len(vec), "preview "+id, version, db.EmbeddingToBlob(vec)); err != nil {
		t.Fatal(err)
	}
}

func randomVec(rng *rand.Rand, dim int) []float32 {
	v := make([]float32, dim)
	for i := range v {
		v[i] = float32(rng.NormFloat64())
	}
	return v
}

func ids(rs []db.VectorSearchResult) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.SourceID
	}
	return out
}

// WHY. The index replaces the row-store scan only for speed. It must return exactly the rows
// db.VectorSearch returns, in the same order, with the same previews: same version only, only
// active and promoted episodes, only rows in scope. Otherwise switching the backend changes what
// the agent remembers.
func TestIndex_SameRowsAsRowStoreSearch(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	rng := rand.New(rand.NewPCG(1, 2))
	states := []string{"active", "promoted", "stale", "deduped"}
	for i := range 300 {
		addEpisode(t, store, fmt.Sprintf("ep%03d", i), states[i%len(states)], testVersion, randomVec(rng, 16))
	}
	for i := range 50 { // another vector space: never compared with v1 queries
		addEpisode(t, store, fmt.Sprintf("ep%03d", i), "active", "v2", randomVec(rng, 16))
	}
	scoped := db.Scope{Kind: "channel", ID: "c1"}
	for i := 0; i < 300; i += 3 {
		if _, err := store.ExecContext(ctx, `INSERT INTO memory_scope (memory_layer, memory_row_id, scope_kind, scope_id) VALUES ('episodic_memory', ?, ?, ?)`,
			fmt.Sprintf("ep%03d", i), scoped.Kind, scoped.ID); err != nil {
			t.Fatal(err)
		}
	}
	ix := openIndex(t, store, filepath.Join(t.TempDir(), FileName), "store-a")
	for q := range 20 {
		qv := randomVec(rng, 16)
		for _, filters := range [][]db.Scope{nil, {scoped}} {
			want := db.VectorSearch(ctx, store, qv, testVersion, 20, filters, db.SearchPool{})
			got, _, err := ix.Search(ctx, qv, testVersion, 20, filters, db.SearchPool{})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(ids(got), ids(want)) {
				t.Fatalf("query %d filters %v: index %v, row store %v", q, filters, ids(got), ids(want))
			}
			for i := range got {
				if got[i].ContentPreview != want[i].ContentPreview {
					t.Fatalf("preview of %s: %q, want %q", got[i].SourceID, got[i].ContentPreview, want[i].ContentPreview)
				}
			}
		}
	}
}

// WHY. Memory changes while the daemon runs. A vector embedded after the index opened must be
// found at the next search; a demoted row must drop out at once (state is read from the row
// store, never copied); a deleted embedding must drop out and leave the index.
func TestIndex_FollowsTheRowStore(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	addEpisode(t, store, "old", "active", testVersion, []float32{0, 1})
	ix := openIndex(t, store, filepath.Join(t.TempDir(), FileName), "store-a")
	q := []float32{1, 0}

	addEpisode(t, store, "new", "active", testVersion, []float32{1, 0.1})
	got, st, err := ix.Search(ctx, q, testVersion, 5, nil, db.SearchPool{})
	if err != nil || !slices.Equal(ids(got), []string{"new", "old"}) || st.Copied == 0 {
		t.Fatalf("new vector: got %v copied %d err %v", ids(got), st.Copied, err)
	}

	if _, err := store.ExecContext(ctx, `UPDATE episodic_memory SET memory_state = 'stale' WHERE id = 'new'`); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = ix.Search(ctx, q, testVersion, 5, nil, db.SearchPool{}); !slices.Equal(ids(got), []string{"old"}) {
		t.Fatalf("demoted row still returned: %v", ids(got))
	}

	if _, err := store.ExecContext(ctx, `DELETE FROM embeddings WHERE source_id = 'old'`); err != nil {
		t.Fatal(err)
	}
	got, st, _ = ix.Search(ctx, q, testVersion, 5, nil, db.SearchPool{})
	if len(got) != 0 || st.Gone != 1 {
		t.Fatalf("deleted embedding: got %v gone %d", ids(got), st.Gone)
	}
	if _, st, _ = ix.Search(ctx, q, testVersion, 5, nil, db.SearchPool{}); st.Gone != 0 {
		t.Fatalf("a deleted embedding must leave the index once, gone %d on the next search", st.Gone)
	}
}

// WHY. The nearest rows can be mostly ineligible (a burst of stale or out-of-scope memories).
// The search must fetch deeper until it has limit eligible rows, not return fewer than exist.
func TestIndex_FetchesDeeperWhenNearestRowsAreNotEligible(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	for i := range 40 { // the 40 nearest rows are stale
		addEpisode(t, store, fmt.Sprintf("stale%02d", i), "stale", testVersion, []float32{1, float32(i) * 0.001})
	}
	for i := range 3 {
		addEpisode(t, store, fmt.Sprintf("live%d", i), "active", testVersion, []float32{0.2, 1 + float32(i)})
	}
	ix := openIndex(t, store, filepath.Join(t.TempDir(), FileName), "store-a")
	got, st, err := ix.Search(ctx, []float32{1, 0}, testVersion, 2, nil, db.SearchPool{})
	if err != nil || len(got) != 2 || st.Rounds < 2 {
		t.Fatalf("want 2 live rows after more than one fetch, got %v rounds %d err %v", ids(got), st.Rounds, err)
	}
}

// WHY. An index file made for another row store (a copied instance, a restored backup) carries
// that store's rowid watermark. Trusted, it would skip this store's rows below the watermark,
// and the agent would never recall them. It must be rebuilt.
func TestIndex_RebuildsForAnotherStore(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), FileName)
	a := testutil.TempStore(t)
	addEpisode(t, a, "a1", "active", testVersion, []float32{1, 0})
	_ = openIndex(t, a, path, "store-a").Close() // watermark = a1's rowid

	b := testutil.TempStore(t)
	addEpisode(t, b, "b1", "active", testVersion, []float32{1, 0}) // same rowid as a1
	addEpisode(t, b, "b2", "active", testVersion, []float32{1, 0.5})
	ixB := openIndex(t, b, path, "store-b")
	got, _, _ := ixB.Search(ctx, []float32{1, 0}, testVersion, 5, nil, db.SearchPool{})
	if !slices.Equal(ids(got), []string{"b1", "b2"}) {
		t.Fatalf("store b must see all and only its own vectors: got %v", ids(got))
	}
}

// WHY. The index is a copy the row store can rebuild. A file that cannot open (corrupt, written by
// another DuckDB version) must be rebuilt, or the instance stays on the slow path at every start.
func TestIndex_RebuildsAFileThatCannotOpen(t *testing.T) {
	store := testutil.TempStore(t)
	addEpisode(t, store, "e1", "active", testVersion, []float32{1, 0})
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte("not a duckdb file"), 0o600); err != nil {
		t.Fatal(err)
	}
	ix := openIndex(t, store, path, "store-a")
	if ix.Recovered == nil {
		t.Fatal("want the open error recorded in Recovered")
	}
	if got, _, _ := ix.Search(context.Background(), []float32{1, 0}, testVersion, 5, nil, db.SearchPool{}); !slices.Equal(ids(got), []string{"e1"}) {
		t.Fatalf("rebuilt index: got %v", ids(got))
	}
}

// WHY. Calling Sync in the background after consolidation backfill lets the next interactive
// Search run with zero synchronous copy latency (st.Copied == 0).
func TestIndex_SyncPreloadsBeforeSearch(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	addEpisode(t, store, "e1", "active", testVersion, []float32{0, 1})
	ix := openIndex(t, store, filepath.Join(t.TempDir(), FileName), "store-a")

	addEpisode(t, store, "e2", "active", testVersion, []float32{1, 0})
	addEpisode(t, store, "e3", "active", testVersion, []float32{0.9, 0.1})

	copied, err := ix.Sync(ctx)
	if err != nil || copied != 2 {
		t.Fatalf("Sync: copied=%d err=%v, want 2", copied, err)
	}
	got, st, err := ix.Search(ctx, []float32{1, 0}, testVersion, 5, nil, db.SearchPool{})
	if err != nil || st.Copied != 0 || !slices.Equal(ids(got), []string{"e2", "e3", "e1"}) {
		t.Fatalf("post-Sync Search: got=%v copied=%d err=%v", ids(got), st.Copied, err)
	}
}
