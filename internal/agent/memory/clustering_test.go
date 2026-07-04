package memory

import "testing"

// Threshold-incremental clustering must group near-parallel vectors together, separate distant
// ones, respect the threshold (tighter threshold -> more clusters), keep the centroid as the
// members' mean, and never force a zero-vector item into a group.
func TestAssignClusters(t *testing.T) {
	// Two well-separated directions in 2D, plus near-duplicates of each.
	a1 := ClusterItem{"a1", []float32{1, 0}}
	a2 := ClusterItem{"a2", []float32{0.99, 0.14}} // ~8 deg from a1
	b1 := ClusterItem{"b1", []float32{0, 1}}
	b2 := ClusterItem{"b2", []float32{0.14, 0.99}} // ~8 deg from b1
	items := []ClusterItem{a1, a2, b1, b2}

	// A moderate threshold groups each near-parallel pair (cos ~0.99) but separates the two
	// orthogonal directions (cos ~0).
	clusters, assignments, unclustered := AssignClusters(items, 0.9)
	if len(clusters) != 2 {
		t.Fatalf("expected 2 clusters for two separated pairs, got %d", len(clusters))
	}
	if len(unclustered) != 0 {
		t.Fatalf("no item should be unclustered, got %v", unclustered)
	}
	byKey := map[string]int{}
	for _, as := range assignments {
		byKey[as.Key] = as.ClusterID
	}
	if byKey["a1"] != byKey["a2"] {
		t.Fatal("a1 and a2 (near-parallel) must share a cluster")
	}
	if byKey["b1"] != byKey["b2"] {
		t.Fatal("b1 and b2 (near-parallel) must share a cluster")
	}
	if byKey["a1"] == byKey["b1"] {
		t.Fatal("the two orthogonal directions must be in different clusters")
	}

	// A near-1.0 threshold is tighter: the ~8-degree neighbours no longer merge -> 4 clusters.
	tight, _, _ := AssignClusters(items, 0.999)
	if len(tight) != 4 {
		t.Fatalf("a near-1.0 threshold must keep items separate, got %d clusters", len(tight))
	}

	// The centroid of a two-member cluster is the mean of its members.
	one := []ClusterItem{{"x", []float32{2, 0}}, {"y", []float32{0, 2}}}
	cl, _, _ := AssignClusters(one, -1) // threshold -1 forces everything into one cluster
	if len(cl) != 1 || len(cl[0].Centroid) != 2 || cl[0].Centroid[0] != 1 || cl[0].Centroid[1] != 1 {
		t.Fatalf("centroid must be the members' mean, got %+v", cl)
	}

	// A zero-dimension vector cannot be placed and is returned unclustered.
	_, _, un := AssignClusters([]ClusterItem{{"z", nil}}, 0.9)
	if len(un) != 1 || un[0] != "z" {
		t.Fatalf("a zero vector must be unclustered, got %v", un)
	}
}
