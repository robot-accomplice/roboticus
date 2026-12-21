// HippoRAG-style associative retrieval prototype (v1.4.0 investigation): a Personalized
// PageRank (spreading activation) over the existing knowledge-graph adjacency. Where the
// tiered retrieval and graph_query tool answer "what is DIRECTLY connected to X", PPR
// surfaces entities most ASSOCIATED with a seed set even without a direct edge — the
// hippocampal-indexing idea HippoRAG applies to memory. It reuses the knowledge_facts graph
// (no new store), so the prototype is a projection over data we already have.
package memory

import "sort"

// RankedEntity is a PPR-scored entity: the canonical key, its display surface form, and the
// accumulated associative mass (higher = more associated with the seeds).
type RankedEntity struct {
	Key   string
	Name  string
	Score float64
}

const (
	defaultPPRDamping = 0.85
	defaultPPRIters   = 20
)

// PersonalizedPageRank runs Personalized PageRank seeded at the given entities and returns
// the OTHER entities ranked by associative mass (seeds themselves are excluded). Association
// is treated as bidirectional (forward + reverse edges) since retrieval relatedness is not
// directional. damping is the spread probability (restart = 1-damping); pass 0 for the
// default 0.85. iters bounds the power iteration; pass 0 for the default. Returns nil when no
// seed resolves to a known graph node.
func (g *KnowledgeGraph) PersonalizedPageRank(seeds []string, damping float64, iters int) []RankedEntity {
	if g == nil {
		return nil
	}
	if damping <= 0 || damping >= 1 {
		damping = defaultPPRDamping
	}
	if iters <= 0 {
		iters = defaultPPRIters
	}

	seedKeys := map[string]bool{}
	for _, s := range seeds {
		k := canonicalEntityKey(s)
		if _, ok := g.originals[k]; ok {
			seedKeys[k] = true
		}
	}
	if len(seedKeys) == 0 {
		return nil
	}
	seedMass := 1.0 / float64(len(seedKeys))
	seedVec := make(map[string]float64, len(seedKeys))
	rank := make(map[string]float64, len(seedKeys))
	for k := range seedKeys {
		seedVec[k] = seedMass
		rank[k] = seedMass
	}

	for i := 0; i < iters; i++ {
		rank = g.pprStep(rank, seedVec, seedKeys, seedMass, damping)
	}

	out := make([]RankedEntity, 0, len(rank))
	for k, v := range rank {
		if seedKeys[k] || v <= 0 {
			continue
		}
		out = append(out, RankedEntity{Key: k, Name: g.originals[k], Score: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func (g *KnowledgeGraph) bidirectionalNeighbors(k string) []string {
	set := map[string]struct{}{}
	for _, e := range g.forward[k] {
		set[canonicalEntityKey(e.To)] = struct{}{}
	}
	for _, e := range g.reverse[k] {
		set[canonicalEntityKey(e.To)] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	return out
}

func (g *KnowledgeGraph) pprStep(rank, seedVec map[string]float64, seedKeys map[string]bool, seedMass, damping float64) map[string]float64 {
	next := make(map[string]float64, len(rank))
	// Restart: (1-damping) of every seed's mass teleports back to the seeds.
	for k, v := range seedVec {
		next[k] += (1 - damping) * v
	}
	// Spread: damping of each node's mass flows evenly to its neighbors; a dangling
	// node (no edges) returns its share to the seeds so mass is conserved.
	for k, mass := range rank {
		nb := g.bidirectionalNeighbors(k)
		if len(nb) == 0 {
			for sk := range seedKeys {
				next[sk] += damping * mass * seedMass
			}
			continue
		}
		share := damping * mass / float64(len(nb))
		for _, n := range nb {
			next[n] += share
		}
	}
	return next
}
