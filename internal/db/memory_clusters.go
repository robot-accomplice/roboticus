package db

import (
	"context"
	"database/sql"
)

// EmbeddingForClustering is one embedded memory ready to cluster: its (source_table, source_id)
// key, a short content preview (for labeling), and the decoded embedding vector.
type EmbeddingForClustering struct {
	SourceTable    string
	SourceID       string
	ContentPreview string
	// Version is the embedding_version the vector was stored under. Vectors with different
	// versions live in different spaces and must never be compared (KOP-455).
	Version string
	Vec     []float32
}

// ClusteringNeedsRebuild reports whether the embeddings table differs from the persisted
// memory_clusters summary (new unclustered embeddings or deleted/pruned embeddings). Avoids
// loading all vectors into RAM and rewriting memory_clusters on idle ticks with no vector churn.
func (s *Store) ClusteringNeedsRebuild(ctx context.Context) bool {
	if s == nil {
		return false
	}
	var unassigned int
	if err := s.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM embeddings WHERE cluster_id IS NULL AND embedding_blob IS NOT NULL)`).Scan(&unassigned); err != nil {
		return true
	}
	if unassigned != 0 {
		return true
	}
	var totalEmbeddings, clusteredSize int
	if err := s.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM embeddings WHERE embedding_blob IS NOT NULL`).Scan(&totalEmbeddings); err != nil {
		return true
	}
	if err := s.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(size), 0) FROM memory_clusters`).Scan(&clusteredSize); err != nil {
		return true
	}
	return totalEmbeddings != clusteredSize
}

// LoadEmbeddingsForClustering returns every stored embedding with a decodable vector, ordered
// deterministically by (source_table, source_id) so the incremental clustering pass is stable
// run to run. Rows with an empty/unreadable blob are skipped. Each row carries its version so the
// caller can keep vectors from different embedding spaces apart.
func (s *Store) LoadEmbeddingsForClustering(ctx context.Context) ([]EmbeddingForClustering, error) {
	rows, err := s.QueryContext(ctx,
		`SELECT source_table, source_id, COALESCE(content_preview, ''), COALESCE(embedding_version, ''), embedding_blob
		   FROM embeddings
		  WHERE embedding_blob IS NOT NULL
		  ORDER BY source_table, source_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []EmbeddingForClustering
	for rows.Next() {
		var e EmbeddingForClustering
		var blob []byte
		if err := rows.Scan(&e.SourceTable, &e.SourceID, &e.ContentPreview, &e.Version, &blob); err != nil {
			return nil, err
		}
		e.Vec = BlobToEmbedding(blob)
		if len(e.Vec) == 0 {
			continue
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ClusterIDsFor returns the cluster id assigned to each (sourceTable, id) embedding, for the ids
// that have one. Absent ids (unclustered, or no clustering run yet) are simply missing from the
// map — the caller treats a missing/empty cluster as "no cluster", so cluster-aware logic
// degrades to the pre-clustering behavior. Used by cluster-aware retrieval.
func (s *Store) ClusterIDsFor(ctx context.Context, sourceTable string, ids []string) map[string]string {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, sourceTable)
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	q := `SELECT source_id, cluster_id FROM embeddings
	       WHERE source_table = ? AND cluster_id IS NOT NULL AND source_id IN (` + joinComma(placeholders) + `)`
	rows, err := s.QueryContext(ctx, q, args...)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sid, cid string
		if rows.Scan(&sid, &cid) == nil {
			out[sid] = cid
		}
	}
	return out
}

// joinComma joins tokens with ", " (small local helper for the IN-list placeholders).
func joinComma(tokens []string) string {
	out := ""
	for i, t := range tokens {
		if i > 0 {
			out += ", "
		}
		out += t
	}
	return out
}

// ClusterSummary is a cluster for display: its id, keyword label, and member count (no centroid).
type ClusterSummary struct {
	ID    string
	Label string
	Size  int
}

// ListClusters returns the persisted clusters for the dashboard, largest first then by label, so
// the operator sees what the agent knows grouped by topic. Empty until a clustering run has occurred.
func (s *Store) ListClusters(ctx context.Context) ([]ClusterSummary, error) {
	rows, err := s.QueryContext(ctx,
		`SELECT id, label, size FROM memory_clusters ORDER BY size DESC, label ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ClusterSummary
	for rows.Next() {
		var c ClusterSummary
		if err := rows.Scan(&c.ID, &c.Label, &c.Size); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ClusterRecord is one persisted cluster: its id, keyword label, member count, and centroid.
type ClusterRecord struct {
	ID       string
	Label    string
	Size     int
	Centroid []float32
}

// ClusterMembership assigns one embedded memory to a cluster.
type ClusterMembership struct {
	SourceTable string
	SourceID    string
	ClusterID   string
}

// ReplaceMemoryClusters atomically replaces the entire clustering: it clears the prior clusters
// and cluster_ids, then writes the new cluster rows and per-embedding memberships in one
// transaction — so a reader never sees a half-reclustered state, and clusters stay a clean
// rebuildable projection of the current embeddings.
func (s *Store) ReplaceMemoryClusters(ctx context.Context, clusters []ClusterRecord, members []ClusterMembership) error {
	return s.InTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM memory_clusters`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE embeddings SET cluster_id = NULL WHERE cluster_id IS NOT NULL`); err != nil {
			return err
		}
		for _, c := range clusters {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO memory_clusters (id, label, size, centroid_blob, dimensions, updated_at)
				 VALUES (?, ?, ?, ?, ?, datetime('now'))`,
				c.ID, c.Label, c.Size, EmbeddingToBlob(c.Centroid), len(c.Centroid)); err != nil {
				return err
			}
		}
		for _, m := range members {
			if _, err := tx.ExecContext(ctx,
				`UPDATE embeddings SET cluster_id = ? WHERE source_table = ? AND source_id = ?`,
				m.ClusterID, m.SourceTable, m.SourceID); err != nil {
				return err
			}
		}
		return nil
	})
}
