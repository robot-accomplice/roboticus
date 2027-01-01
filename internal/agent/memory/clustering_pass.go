package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// phaseClustering rebuilds the knowledge-graph clusters over the freshly-backfilled embeddings as
// part of memory curation, so cluster-aware recall + the dashboard view see current groupings
// without a manual `memory cluster` run. Skips the full-corpus load/rewrite when no embeddings
// were added or removed since the last clustering pass or when an interactive turn is in flight.
// Best-effort: a clustering failure never fails curation.
func (p *ConsolidationPipeline) phaseClustering(ctx context.Context, store *db.Store) int {
	if p.turnBusy() {
		notePhase(ctx, "clustering", 0, "skipped: turn in flight")
		return 0
	}
	if store != nil && !store.ClusteringNeedsRebuild(ctx) {
		notePhase(ctx, "clustering", 0, "no embedding changes since last clustering")
		return 0
	}
	n, err := ClusterMemories(ctx, store, DefaultClusterThreshold)
	if err != nil {
		log.Warn().Err(err).Msg("memory curation: clustering pass failed (non-fatal)")
		return 0
	}
	return n
}

// DefaultClusterThreshold is the cosine cutoff the clustering pass uses when the caller passes 0:
// tuned so semantically-related memories group while distinct topics stay separate. Tunable by
// the caller; the pure AssignClusters takes any threshold.
const DefaultClusterThreshold = 0.82

// ClusterMemories runs a full knowledge-graph clustering pass over every stored embedding, one
// embedding space at a time, so vectors from different versions are never compared: load
// -> threshold-incremental AssignClusters -> derive a keyword label per cluster -> persist,
// replacing the prior grouping. It is a background/consolidation-time projection (deterministic in
// id order). threshold <= 0 uses DefaultClusterThreshold. Returns the number of clusters formed.
func ClusterMemories(ctx context.Context, store *db.Store, threshold float64) (int, error) {
	if threshold <= 0 {
		threshold = DefaultClusterThreshold
	}
	rows, err := store.LoadEmbeddingsForClustering(ctx)
	if err != nil {
		return 0, err
	}
	// KOP-455: cluster each embedding space on its own. A space is the stored version plus the
	// vector length, so a row whose length does not match its version also stays apart.
	spaces := map[string][]ClusterItem{}
	var order []string
	previews := make(map[string]string, len(rows))
	for _, r := range rows {
		key := r.SourceTable + ":" + r.SourceID
		space := fmt.Sprintf("%s#%d", r.Version, len(r.Vec))
		if _, seen := spaces[space]; !seen {
			order = append(order, space)
		}
		spaces[space] = append(spaces[space], ClusterItem{Key: key, Vec: r.Vec})
		previews[key] = r.ContentPreview
	}
	sort.Strings(order)

	var records []db.ClusterRecord
	var members []db.ClusterMembership
	for _, space := range order {
		clusters, _, _ := AssignClusters(spaces[space], threshold)
		for _, c := range clusters {
			id := fmt.Sprintf("c%03d", len(records))
			records = append(records, db.ClusterRecord{ID: id, Label: clusterLabel(c, previews), Size: len(c.Members), Centroid: c.Centroid})
			for _, key := range c.Members {
				st, sid, ok := strings.Cut(key, ":")
				if !ok {
					continue
				}
				members = append(members, db.ClusterMembership{SourceTable: st, SourceID: sid, ClusterID: id})
			}
		}
		log.Debug().Str("space", space).Int("items", len(spaces[space])).Int("clusters", len(clusters)).
			Msg("memory clustering: space clustered")
	}
	if err := store.ReplaceMemoryClusters(ctx, records, members); err != nil {
		return 0, err
	}
	return len(records), nil
}

// clusterLabel derives a short topical label from the most frequent meaningful word across the
// cluster members' content previews. Cheap + deterministic (argmax over frequency, then
// lexicographic) — no per-cluster LLM cost. Falls back to "cluster" when nothing meaningful remains.
func clusterLabel(c *Cluster, previews map[string]string) string {
	freq := map[string]int{}
	for _, key := range c.Members {
		for _, w := range labelTokens(previews[key]) {
			freq[w]++
		}
	}
	best, bestN := "", 0
	for w, n := range freq {
		if n > bestN || (n == bestN && (best == "" || w < best)) {
			bestN, best = n, w
		}
	}
	if best == "" {
		return "cluster"
	}
	return best
}

// labelClusterStopwords are common words dropped from cluster labels so the label reflects the
// cluster's TOPIC, not filler.
var labelClusterStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "that": true, "this": true, "from": true,
	"was": true, "were": true, "are": true, "has": true, "have": true, "had": true, "you": true,
	"your": true, "his": true, "her": true, "its": true, "their": true, "not": true, "but": true,
	"can": true, "will": true, "would": true, "should": true, "into": true, "when": true, "what": true,
}

// labelTokens lowercases text and splits it into meaningful label candidates: alphabetic words
// of 4+ chars that are not stopwords.
func labelTokens(text string) []string {
	var out []string
	for _, raw := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return r < 'a' || r > 'z'
	}) {
		if len(raw) >= 4 && !labelClusterStopwords[raw] {
			out = append(out, raw)
		}
	}
	return out
}
