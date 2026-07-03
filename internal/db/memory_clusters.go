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
	Vec            []float32
}

// LoadEmbeddingsForClustering returns every stored embedding with a decodable vector, ordered
// deterministically by (source_table, source_id) so the incremental clustering pass is stable
// run to run. Rows with an empty/unreadable blob are skipped.
func (s *Store) LoadEmbeddingsForClustering(ctx context.Context) ([]EmbeddingForClustering, error) {
	rows, err := s.QueryContext(ctx,
		`SELECT source_table, source_id, COALESCE(content_preview, ''), embedding_blob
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
		if err := rows.Scan(&e.SourceTable, &e.SourceID, &e.ContentPreview, &blob); err != nil {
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
