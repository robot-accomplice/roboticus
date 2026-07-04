package memory

import "testing"

// Personalized PageRank surfaces entities ASSOCIATED with a seed via multi-hop paths,
// ranks closer neighbors higher, and does not bleed mass into a disconnected component.
func TestPersonalizedPageRank(t *testing.T) {
	// PPR spreads over TRAVERSABLE (canonical) relations, so use depends_on.
	g := NewKnowledgeGraph([]GraphFactRow{
		{Subject: "A", Relation: "depends_on", Object: "B"},
		{Subject: "B", Relation: "depends_on", Object: "C"},
		{Subject: "X", Relation: "depends_on", Object: "Y"}, // disconnected from A
	})

	ranked := g.PersonalizedPageRank([]string{"A"}, 0, 0)
	if len(ranked) == 0 {
		t.Fatal("expected associative results for a connected seed")
	}
	score := map[string]float64{}
	for _, r := range ranked {
		score[r.Key] = r.Score
	}
	if score["b"] <= 0 {
		t.Errorf("1-hop neighbor B must accumulate mass, got %v", score["b"])
	}
	if score["c"] <= 0 {
		t.Errorf("2-hop C must accumulate associative mass (spreading activation), got %v", score["c"])
	}
	if score["b"] < score["c"] {
		t.Errorf("closer B (%v) should outrank farther C (%v)", score["b"], score["c"])
	}
	if score["x"] > 0 || score["y"] > 0 {
		t.Errorf("a disconnected component must get zero mass: x=%v y=%v", score["x"], score["y"])
	}
	// The seed itself is not returned as its own association.
	if _, ok := score["a"]; ok {
		t.Error("the seed must be excluded from associative results")
	}

	if g.PersonalizedPageRank([]string{"nonexistent-entity"}, 0, 0) != nil {
		t.Error("a seed that matches no graph node must return nil")
	}
}
