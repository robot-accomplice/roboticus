// Code organization: pure knowledge-graph clustering (threshold-incremental) kept I/O-free
// here so the grouping is deterministic and table-testable; the persistence + consumers live
// separately (a growing memory store clusters on the embeddings that already exist).
package memory

// ClusterItem is one embedded memory to cluster: a stable key (e.g. "source_table:source_id")
// and its embedding vector.
type ClusterItem struct {
	Key string
	Vec []float32
}

// Cluster is a formed cluster: its 0-based id, member keys (in insertion order), and the running
// mean of its members' vectors (its centroid).
type Cluster struct {
	ID       int
	Members  []string
	Centroid []float32
	sum      []float64 // running component-wise sum for O(D) incremental centroid updates
}

// ClusterAssignment maps one item key to the cluster it joined.
type ClusterAssignment struct {
	Key       string
	ClusterID int
}

// AssignClusters groups items by embedding with single-pass THRESHOLD-INCREMENTAL clustering: each
// item joins the existing cluster whose centroid has the highest cosine similarity to it AT OR
// ABOVE threshold; if none qualifies it seeds a new cluster. The joined cluster's centroid is
// updated incrementally in O(D) via a running sum so later items compare against the updated group.
//
// Deterministic in input order (a stable ordering — e.g. by id — yields stable clusters run to
// run). threshold is in [0,1]: higher = tighter, more numerous, smaller clusters. Items with an
// empty/zero-dimension vector cannot be placed and are returned in `unclustered`, never forced
// into a group.
func AssignClusters(items []ClusterItem, threshold float64) (clusters []*Cluster, assignments []ClusterAssignment, unclustered []string) {
	for _, it := range items {
		if len(it.Vec) == 0 {
			unclustered = append(unclustered, it.Key)
			continue
		}
		best, bestSim := -1, threshold
		for i, c := range clusters {
			if sim := CosineSimilarity(it.Vec, c.Centroid); sim >= bestSim {
				bestSim, best = sim, i
			}
		}
		if best < 0 {
			sum := make([]float64, len(it.Vec))
			centroid := make([]float32, len(it.Vec))
			for j, v := range it.Vec {
				sum[j] = float64(v)
				centroid[j] = v
			}
			c := &Cluster{ID: len(clusters), Members: []string{it.Key}, Centroid: centroid, sum: sum}
			clusters = append(clusters, c)
			assignments = append(assignments, ClusterAssignment{Key: it.Key, ClusterID: c.ID})
			continue
		}
		c := clusters[best]
		c.Members = append(c.Members, it.Key)
		n := float64(len(c.Members))
		for j, v := range it.Vec {
			c.sum[j] += float64(v)
			c.Centroid[j] = float32(c.sum[j] / n)
		}
		assignments = append(assignments, ClusterAssignment{Key: it.Key, ClusterID: c.ID})
	}
	return clusters, assignments, unclustered
}
