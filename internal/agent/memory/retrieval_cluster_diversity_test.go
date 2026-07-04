package memory

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/db"
)

// Cluster-aware retrieval caps how many top results come from one cluster so recall spans topics.
// With five high-scoring memories in cluster A and two lower-scoring in cluster B, a tight budget
// WITHOUT clustering admits only cluster-A items; WITH clustering the per-cluster cap pulls the
// cluster-B items into the top instead. Absent cluster ids, behavior is unchanged (degrade-safe).
func TestRankAndRenderEpisodic_ClusterDiversity(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "diversity.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)

	// Five cluster-A memories (higher score: newer) + two cluster-B (lower: older). Equal content
	// length so the char budget admits a fixed count.
	const pad = "....................." // 21 chars -> each rendered line is a stable width
	cands := []episodicCandidate{
		{id: "a0", content: "aaa" + pad, ageDays: 0.00, ftsHit: true},
		{id: "a1", content: "aaa" + pad, ageDays: 0.01, ftsHit: true},
		{id: "a2", content: "aaa" + pad, ageDays: 0.02, ftsHit: true},
		{id: "a3", content: "aaa" + pad, ageDays: 0.03, ftsHit: true},
		{id: "a4", content: "aaa" + pad, ageDays: 0.04, ftsHit: true},
		{id: "b0", content: "bbb" + pad, ageDays: 1.00, ftsHit: true},
		{id: "b1", content: "bbb" + pad, ageDays: 1.10, ftsHit: true},
	}
	// The budget counts CONTENT chars (used += len(content)); size it to admit exactly 5 items.
	maxChars := 5 * len("aaa"+pad)

	// Control: no clustering run -> cluster ids absent -> top results are all cluster A.
	got := mr.rankAndRenderEpisodic(ctx, cands, nil, 0, maxChars)
	if strings.Contains(got, "bbb") {
		t.Fatalf("without clustering, the tight budget must admit only the higher-scoring cluster-A items:\n%s", got)
	}

	// Cluster the embeddings: a* -> cA, b* -> cB.
	seedCluster := func(id, cluster string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO embeddings (source_table, source_id, dimensions, content_preview, embedding_version, cluster_id)
			 VALUES ('episodic_memory', ?, 0, '', 'test', ?)`,
			id, cluster); err != nil {
			t.Fatalf("seed cluster: %v", err)
		}
	}
	for _, id := range []string{"a0", "a1", "a2", "a3", "a4"} {
		seedCluster(id, "cA")
	}
	seedCluster("b0", "cB")
	seedCluster("b1", "cB")

	// With clustering, the per-cluster cap pulls the cluster-B memories into the top.
	got = mr.rankAndRenderEpisodic(ctx, cands, nil, 0, maxChars)
	if !strings.Contains(got, "bbb") {
		t.Fatalf("with clustering, the diversity cap must surface the cluster-B memory:\n%s", got)
	}
}
