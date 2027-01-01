// Code organization: part of package memory. Distills observed tool efficacy per use case.
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// A tool's SURFACE is derivable and is therefore not worth storing: its name, description and
// parameter schema are declared, re-readable at any moment, and already reach the model through the
// tool catalog. What is not derivable by any means other than spending turns to find out is how
// well a given tool actually performs a given kind of task: that http_fetch answers this class of
// question and browser_read_page does not, that one of them takes six seconds and the other ninety.
//
// The system was already recording everything needed to know that and throwing it away at the end
// of every turn (see EpisodeSummary.ToolOutcomes). This phase keeps it: it groups episodes by what
// they were TRYING to do, tallies how each tool fared within each group, and promotes the recurring
// result into semantic memory, where recall_memory can reach it.
//
// Grouping is by embedding cluster, not by matching goal text. Two turns that both meant "record a
// note" almost never share a phrase, so a string key would produce one singleton group per episode
// and never reach a support threshold, the fact would be captured and still never learned.

// MinToolEfficacySupport is how many episodes in one use-case cluster must have exercised a tool
// before its record is promoted. Higher than MinDistillSupport for a comparison and equal to it for
// a single tool: calling one tool better than another off two data points is how a fluke becomes
// doctrine, and this knowledge STEERS future tool choice rather than merely describing the past.
const MinToolEfficacySupport = 3

// MinToolEfficacyComparisonSupport is the per-tool floor before two tools in the same cluster are
// compared against each other.
const MinToolEfficacyComparisonSupport = 2

// toolEfficacyClusterThreshold is the cosine similarity at which two episode goals are treated as
// the same kind of task. Deliberately loose: the grouping only has to be right enough that "record
// a tick" and "note that the run finished" land together.
const toolEfficacyClusterThreshold = 0.82

// toolEfficacyCategory is the semantic_memory category these facts are promoted under.
const toolEfficacyCategory = "tool_efficacy"

// toolTally accumulates one tool's observed record within one use-case cluster.
type toolTally struct {
	tool       string
	attempts   int
	successes  int
	totalMs    int64
	episodeIDs map[string]struct{}
}

func (t *toolTally) successRate() float64 {
	if t.attempts == 0 {
		return 0
	}
	return float64(t.successes) / float64(t.attempts)
}

func (t *toolTally) meanMs() int64 {
	if t.attempts == 0 {
		return 0
	}
	return t.totalMs / int64(t.attempts)
}

// efficacyEpisode is one episode reduced to what this phase needs: what it was trying to do, and
// how each tool it used fared.
type efficacyEpisode struct {
	id       string
	goal     string
	outcomes []EpisodeToolOutcome
}

// phaseToolEfficacyDistillation is the pipeline entry point. It is a no-op without an embedding
// client: without one the goals cannot be clustered, and falling back to string-matched goals would
// silently produce singleton groups that never promote: a phase that appears to run and learns
// nothing. Reporting zero is honest; pretending to cluster is not.
func (p *ConsolidationPipeline) phaseToolEfficacyDistillation(ctx context.Context, store *db.Store) int {
	if store == nil {
		return 0
	}
	if p.EmbedClient == nil {
		log.Debug().Msg("consolidation: tool-efficacy distillation skipped (no embedding client; goals cannot be clustered)")
		return 0
	}

	cur := p.curation()
	episodes := loadEfficacyEpisodes(ctx, store)
	if len(episodes) < cur.MinToolEfficacySupport {
		return 0
	}

	clusters := clusterEfficacyEpisodes(ctx, p.EmbedClient, episodes, cur.ToolEfficacyClusterThreshold, cur.MinToolEfficacySupport)
	promoted := 0
	for _, group := range clusters {
		promoted += p.promoteClusterEfficacy(ctx, store, group)
	}
	if promoted > 0 {
		log.Info().
			Int("promoted", promoted).
			Int("episodes", len(episodes)).
			Int("use_case_clusters", len(clusters)).
			Str("category", toolEfficacyCategory).
			Msg("consolidation: distilled observed tool efficacy per use case into semantic memory")
	}
	return promoted
}

// loadEfficacyEpisodes reads recent episodes that actually used tools. Episodes with no tool
// outcomes carry no efficacy signal and are skipped rather than counted as evidence of nothing.
func loadEfficacyEpisodes(ctx context.Context, store *db.Store) []efficacyEpisode {
	rows, err := store.QueryContext(ctx,
		`SELECT id, COALESCE(content_json, '') FROM episode_mechanics
		  WHERE memory_state = 'active'
		  ORDER BY created_at DESC
		  LIMIT 400`)
	if err != nil {
		log.Debug().Err(err).Msg("consolidation: tool-efficacy load failed")
		return nil
	}
	defer func() { _ = rows.Close() }()

	var out []efficacyEpisode
	for rows.Next() {
		var id, contentJSON string
		if err := rows.Scan(&id, &contentJSON); err != nil {
			continue
		}
		summary := parseEpisodeSummaryJSON(contentJSON)
		if summary == nil || len(summary.ToolOutcomes) == 0 || strings.TrimSpace(summary.Goal) == "" {
			continue
		}
		out = append(out, efficacyEpisode{id: id, goal: summary.Goal, outcomes: summary.ToolOutcomes})
	}
	return out
}

// clusterEfficacyEpisodes groups episodes whose goals mean the same thing. Episodes whose goal
// cannot be embedded are dropped: an unembeddable goal cannot be placed, and placing it arbitrarily
// would attribute a tool's record to a use case it was never exercised on.
func clusterEfficacyEpisodes(ctx context.Context, embedder embedderForEfficacy, episodes []efficacyEpisode, clusterThreshold float64, minSupport int) [][]efficacyEpisode {
	goals := make([]string, 0, len(episodes))
	for _, ep := range episodes {
		goals = append(goals, ep.goal)
	}
	// One batched call: a per-episode round trip over a 400-row window is the kind of cost that
	// gets a background phase disabled rather than tuned.
	vecs, err := embedder.Embed(ctx, goals, llm.TaskClustering)
	if err != nil || len(vecs) != len(episodes) {
		log.Debug().Err(err).Msg("consolidation: tool-efficacy goal embedding failed; no clusters formed")
		return nil
	}

	byKey := make(map[string]efficacyEpisode, len(episodes))
	items := make([]ClusterItem, 0, len(episodes))
	for i, ep := range episodes {
		if len(vecs[i]) == 0 {
			continue
		}
		byKey[ep.id] = ep
		items = append(items, ClusterItem{Key: ep.id, Vec: vecs[i]})
	}
	if len(items) == 0 {
		return nil
	}

	clusters, _, _ := AssignClusters(items, clusterThreshold)
	out := make([][]efficacyEpisode, 0, len(clusters))
	for _, c := range clusters {
		group := make([]efficacyEpisode, 0, len(c.Members))
		for _, key := range c.Members {
			if ep, ok := byKey[key]; ok {
				group = append(group, ep)
			}
		}
		if len(group) >= minSupport {
			out = append(out, group)
		}
	}
	return out
}

// embedderForEfficacy is the narrow slice of the embedding client this phase needs, so the
// clustering can be exercised without a live embedding service.
type embedderForEfficacy interface {
	Embed(ctx context.Context, texts []string, task llm.EmbedTask) ([][]float32, error)
}

// parseEpisodeSummaryJSON decodes the structured episode record written by EpisodeSummary.JSON.
// Returns nil for anything it cannot read: a malformed row is not evidence, and counting it as an
// episode with no tool outcomes would quietly dilute every support threshold in this file.
func parseEpisodeSummaryJSON(contentJSON string) *EpisodeSummary {
	if strings.TrimSpace(contentJSON) == "" {
		return nil
	}
	var es EpisodeSummary
	if err := json.Unmarshal([]byte(contentJSON), &es); err != nil {
		return nil
	}
	return &es
}

// promoteClusterEfficacy turns one use-case cluster's tallies into semantic memory. The key is
// derived from the cluster's exemplar goal so re-running updates the same row rather than
// accumulating duplicates as evidence grows.
func (p *ConsolidationPipeline) promoteClusterEfficacy(ctx context.Context, store *db.Store, group []efficacyEpisode) int {
	tallies := tallyClusterTools(group)
	if len(tallies) == 0 {
		return 0
	}
	value := renderToolEfficacy(group[0].goal, tallies)
	if value == "" {
		return 0
	}
	support := len(group)
	if p.upsertDistilledFact(ctx, store, toolEfficacyCategory, toolEfficacyCategory+":"+shortHash(group[0].goal), value, support) {
		return 1
	}
	return 0
}

// tallyClusterTools accumulates per-tool records across a cluster, keeping only tools with enough
// observations to say anything, sorted best-first so the rendered advice leads with the winner.
func tallyClusterTools(group []efficacyEpisode) []*toolTally {
	byTool := map[string]*toolTally{}
	for _, ep := range group {
		for _, oc := range ep.outcomes {
			name := strings.TrimSpace(oc.ToolName)
			if name == "" {
				continue
			}
			t, ok := byTool[name]
			if !ok {
				t = &toolTally{tool: name, episodeIDs: map[string]struct{}{}}
				byTool[name] = t
			}
			t.attempts++
			if oc.Success {
				t.successes++
			}
			t.totalMs += oc.DurationMs
			t.episodeIDs[ep.id] = struct{}{}
		}
	}

	out := make([]*toolTally, 0, len(byTool))
	for _, t := range byTool {
		if t.attempts >= MinToolEfficacyComparisonSupport {
			out = append(out, t)
		}
	}
	// Best first: higher success rate wins, faster breaks the tie, name last so the ordering is
	// deterministic and the upserted value does not churn between identical runs.
	sort.Slice(out, func(i, j int) bool {
		if out[i].successRate() != out[j].successRate() {
			return out[i].successRate() > out[j].successRate()
		}
		if out[i].meanMs() != out[j].meanMs() {
			return out[i].meanMs() < out[j].meanMs()
		}
		return out[i].tool < out[j].tool
	})
	return out
}

// renderToolEfficacy writes the tallies as guidance a model can act on. It states the observation
// and its sample size rather than issuing a bare instruction: the record is evidence about past
// runs, and a turn that has a reason to choose otherwise should be able to see what it is
// overriding.
func renderToolEfficacy(exemplarGoal string, tallies []*toolTally) string {
	if len(tallies) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Observed tool performance for tasks like %q:", strings.TrimSpace(exemplarGoal))
	for _, t := range tallies {
		fmt.Fprintf(&b, "\n- %s: succeeded %d/%d time(s), averaging %dms",
			t.tool, t.successes, t.attempts, t.meanMs())
		if t.successes == 0 {
			b.WriteString(" (has never worked for this kind of task)")
		}
	}
	if len(tallies) > 1 {
		best, worst := tallies[0], tallies[len(tallies)-1]
		if best.tool != worst.tool && best.successRate() > worst.successRate() {
			fmt.Fprintf(&b, "\nPrefer %s over %s for this kind of task.", best.tool, worst.tool)
		}
	}
	return b.String()
}
