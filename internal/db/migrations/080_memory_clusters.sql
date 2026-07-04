-- Knowledge-graph clusters (v1.4.0): persisted topical groupings of memories, computed by a
-- threshold-incremental pass over the per-item embeddings that already exist. memory_clusters
-- holds one row per cluster (its keyword label, member count, and centroid); each clustered
-- embedding carries its cluster_id. A clustering run replaces the prior grouping wholesale, so
-- these are a derived, rebuildable projection — never a source of truth.
CREATE TABLE IF NOT EXISTS memory_clusters (
    id            TEXT PRIMARY KEY,
    label         TEXT    NOT NULL DEFAULT '',
    size          INTEGER NOT NULL DEFAULT 0,
    centroid_blob BLOB,
    dimensions    INTEGER NOT NULL DEFAULT 0,
    updated_at    TEXT    NOT NULL DEFAULT (datetime('now'))
);

ALTER TABLE embeddings ADD COLUMN cluster_id TEXT;
CREATE INDEX IF NOT EXISTS idx_embeddings_cluster ON embeddings(cluster_id);
