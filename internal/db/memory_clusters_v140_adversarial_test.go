package db

import (
	"context"
	"testing"
)

// ATTACK 4 (clustering rollback): ReplaceMemoryClusters must be ATOMIC — a mid-pass failure
// must leave NO half-reclustered state readable. The tx does DELETE clusters -> NULL every
// cluster_id -> INSERT new clusters -> UPDATE memberships. If any step fails partway, a reader
// must still see the PRIOR clustering intact, never a torn state. A torn read is a BLOCKER.

// seedEmbeddingForCluster inserts one embedding row so it can carry a cluster_id.
func seedEmbeddingForCluster(t *testing.T, store *Store, id, sourceTable, sourceID string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		id, sourceTable, sourceID, "preview "+sourceID, EmbeddingToBlob([]float32{1, 0, 0}), 3); err != nil {
		t.Fatalf("seed embedding: %v", err)
	}
}

func TestAdversarial_ReplaceMemoryClusters_MidPassFailureRollsBack(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	// Two embeddings that will be clustered.
	seedEmbeddingForCluster(t, store, "e1", "memory_facts", "m1")
	seedEmbeddingForCluster(t, store, "e2", "memory_facts", "m2")

	// 1) Establish a GOOD prior clustering: two clusters, one member each.
	good := []ClusterRecord{
		{ID: "c000", Label: "alpha", Size: 1, Centroid: []float32{1, 0, 0}},
		{ID: "c001", Label: "beta", Size: 1, Centroid: []float32{0, 1, 0}},
	}
	goodMembers := []ClusterMembership{
		{SourceTable: "memory_facts", SourceID: "m1", ClusterID: "c000"},
		{SourceTable: "memory_facts", SourceID: "m2", ClusterID: "c001"},
	}
	if err := store.ReplaceMemoryClusters(ctx, good, goodMembers); err != nil {
		t.Fatalf("seed good clustering: %v", err)
	}

	// Confirm the good state is readable.
	if got := len(mustListClusters(t, store)); got != 2 {
		t.Fatalf("precondition: expected 2 clusters, got %d", got)
	}
	beforeIDs := store.ClusterIDsFor(ctx, "memory_facts", []string{"m1", "m2"})
	if beforeIDs["m1"] != "c000" || beforeIDs["m2"] != "c001" {
		t.Fatalf("precondition: memberships wrong: %+v", beforeIDs)
	}

	// 2) Attempt a REPLACE that fails MID-TRANSACTION. Two cluster records share the id
	// "cdup": the first INSERT succeeds, the second violates the memory_clusters PRIMARY KEY,
	// so the tx errors AFTER it has already DELETEd the old clusters and NULLed every
	// cluster_id in-transaction. If the tx did not roll back, a reader would now see zero
	// clusters and no memberships (the torn state). It MUST roll back.
	torn := []ClusterRecord{
		{ID: "cdup", Label: "x", Size: 1, Centroid: []float32{1, 0, 0}},
		{ID: "cdup", Label: "y", Size: 1, Centroid: []float32{0, 1, 0}}, // duplicate PK -> failure
	}
	tornMembers := []ClusterMembership{
		{SourceTable: "memory_facts", SourceID: "m1", ClusterID: "cdup"},
	}
	err := store.ReplaceMemoryClusters(ctx, torn, tornMembers)
	if err == nil {
		t.Fatal("expected duplicate-cluster-id replace to fail; it did not")
	}

	// 3) The GUARD: the prior clustering must be fully intact — rollback restored it.
	afterClusters := mustListClusters(t, store)
	if len(afterClusters) != 2 {
		t.Fatalf("BLOCKER (torn state): after failed replace expected 2 prior clusters, got %d: %+v", len(afterClusters), afterClusters)
	}
	afterIDs := store.ClusterIDsFor(ctx, "memory_facts", []string{"m1", "m2"})
	if afterIDs["m1"] != "c000" || afterIDs["m2"] != "c001" {
		t.Fatalf("BLOCKER (torn state): memberships not restored by rollback: %+v (want m1=c000, m2=c001)", afterIDs)
	}
	// No trace of the failed partial write may be visible.
	for _, c := range afterClusters {
		if c.ID == "cdup" {
			t.Fatalf("BLOCKER (torn state): partial cluster %q leaked past a rolled-back tx", c.ID)
		}
	}
	if _, leaked := afterIDs["m1"]; afterIDs["m1"] == "cdup" || leaked && afterIDs["m1"] == "cdup" {
		t.Fatalf("BLOCKER (torn state): membership points at rolled-back cluster: %+v", afterIDs)
	}
}

func mustListClusters(t *testing.T, store *Store) []ClusterSummary {
	t.Helper()
	cs, err := store.ListClusters(context.Background())
	if err != nil {
		t.Fatalf("ListClusters: %v", err)
	}
	return cs
}
