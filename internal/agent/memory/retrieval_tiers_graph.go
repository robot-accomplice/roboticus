// Code organization: part of package memory, split from retrieval_tiers.go (~500-line cap).
package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/db"
)

func (mr *Retriever) retrieveKnowledgeFactEvidence(ctx context.Context, query string, mode RetrievalMode, budgetTokens int) []Evidence {
	maxChars := budgetTokens * mr.charsPerToken
	used := 0
	appendEvidence := func(dst []Evidence, ev Evidence) []Evidence {
		if ev.Content == "" {
			return dst
		}
		if used+len(ev.Content) > maxChars {
			return dst
		}
		used += len(ev.Content)
		return append(dst, ev)
	}

	// The newest rows are scanned per pool (db.PoolsOf): one window over every row let the facts
	// source extraction took from mail, all newer, push out every fact of the principal.
	var facts []graphFactRow
	for _, pool := range db.PoolsOf("knowledge_facts") {
		facts = append(facts, mr.scanKnowledgeFacts(ctx, pool)...)
	}

	ordered := rankKnowledgeFactsForQuery(facts, query, mode, mr.config.Settings.CandidateLimit, mr.config.Settings.OutsideRankWeight)
	var evidence []Evidence
	for _, ev := range synthesizeGraphTraversalEvidence(facts, query, mode) {
		evidence = appendEvidence(evidence, ev)
	}
	for _, fact := range ordered {
		evidence = appendEvidence(evidence, Evidence{
			Content:        fmt.Sprintf("%s %s %s", fact.Subject, fact.Relation, fact.Object),
			SourceTier:     TierRelationship,
			SourceID:       fact.ID,
			SourceTable:    "knowledge_facts",
			SourceLabel:    knowledgeFactSourceLabel(fact.Subject, fact.Relation, fact.Object),
			SourceCategory: "graph",
			Outside:        fact.Outside,
			Score:          fact.Confidence,
			AgeDays:        fact.AgeDays,
			AuthorityScore: fact.Confidence,
			RetrievalMode:  mode.String(),
		})
	}
	return evidence
}

// A fact from outside text ranks at outsideWeight of its score (memory.outside_rank_weight).
func rankKnowledgeFactsForQuery(facts []graphFactRow, query string, mode RetrievalMode, limit int, outsideWeight float64) []graphFactRow {
	if len(facts) == 0 {
		return nil
	}

	if query == "" || mode == RetrievalRecency {
		ordered := append([]graphFactRow(nil), facts...)
		sort.SliceStable(ordered, func(i, j int) bool {
			if ordered[i].Confidence == ordered[j].Confidence {
				return ordered[i].AgeDays < ordered[j].AgeDays
			}
			return ordered[i].Confidence > ordered[j].Confidence
		})
		if len(ordered) > limit {
			ordered = ordered[:limit]
		}
		return ordered
	}

	tokens := graphQueryTokens(query)
	if len(tokens) == 0 {
		return rankKnowledgeFactsForQuery(facts, "", mode, limit, outsideWeight)
	}

	scored, seedEntities := scoreSeedKnowledgeFacts(facts, tokens)
	if len(scored) == 0 {
		return rankKnowledgeFactsForQuery(facts, "", mode, limit, outsideWeight)
	}
	if mode == RetrievalGraph {
		scored = appendConnectedKnowledgeFacts(facts, scored, seedEntities)
	}

	sort.SliceStable(scored, func(i, j int) bool {
		left := scored[i]
		right := scored[j]

		leftScore := outsideScaled(left.fact, left.seedScore*10+left.connectScore*5+left.fact.Confidence-left.fact.AgeDays/365, outsideWeight)
		rightScore := outsideScaled(right.fact, right.seedScore*10+right.connectScore*5+right.fact.Confidence-right.fact.AgeDays/365, outsideWeight)
		if leftScore == rightScore {
			return left.fact.ID < right.fact.ID
		}
		return leftScore > rightScore
	})

	ordered := make([]graphFactRow, 0, minInt(len(scored), limit))
	for _, item := range scored {
		ordered = append(ordered, item.fact)
		if len(ordered) == limit {
			break
		}
	}
	return ordered
}

type scoredGraphFact struct {
	fact         graphFactRow
	seedScore    float64
	connected    bool
	connectScore float64
}

func scoreSeedKnowledgeFacts(facts []graphFactRow, tokens []string) ([]scoredGraphFact, map[string]struct{}) {
	scored := make([]scoredGraphFact, 0, len(facts))
	seedEntities := make(map[string]struct{})
	for _, fact := range facts {
		subject := strings.ToLower(fact.Subject)
		relation := strings.ToLower(fact.Relation)
		object := strings.ToLower(fact.Object)

		score := 0.0
		for _, token := range tokens {
			if strings.Contains(subject, token) || strings.Contains(object, token) {
				score += 2.0
			}
			if strings.Contains(relation, token) {
				score += 1.0
			}
		}
		if score > 0 {
			scored = append(scored, scoredGraphFact{fact: fact, seedScore: score})
			seedEntities[subject] = struct{}{}
			seedEntities[object] = struct{}{}
		}
	}
	return scored, seedEntities
}

func appendConnectedKnowledgeFacts(facts []graphFactRow, scored []scoredGraphFact, seedEntities map[string]struct{}) []scoredGraphFact {
	seedIDs := make(map[string]struct{}, len(scored))
	for _, candidate := range scored {
		seedIDs[candidate.fact.ID] = struct{}{}
	}
	for _, fact := range facts {
		if _, alreadySeed := seedIDs[fact.ID]; alreadySeed {
			continue
		}
		_, subjectHit := seedEntities[strings.ToLower(fact.Subject)]
		_, objectHit := seedEntities[strings.ToLower(fact.Object)]
		if !subjectHit && !objectHit {
			continue
		}
		connectScore := 1.0
		if subjectHit && objectHit {
			connectScore = 2.0
		}
		scored = append(scored, scoredGraphFact{
			fact:         fact,
			connected:    true,
			connectScore: connectScore,
		})
	}
	return scored
}

func synthesizeGraphTraversalEvidence(facts []graphFactRow, query string, mode RetrievalMode) []Evidence {
	if len(facts) == 0 || mode != RetrievalGraph || query == "" {
		return nil
	}

	intent := detectGraphTraversalIntent(query)
	matchedEntities := graphMatchedEntities(query, facts)
	if len(matchedEntities) == 0 {
		return nil
	}

	switch intent {
	case graphTraversalPath:
		if len(matchedEntities) < 2 {
			return nil
		}
		return buildGraphPathEvidence(facts, matchedEntities[0], matchedEntities[1])
	case graphTraversalImpact:
		return buildGraphExpansionEvidence(facts, matchedEntities, true)
	case graphTraversalExpand:
		return buildGraphExpansionEvidence(facts, matchedEntities, false)
	default:
		return nil
	}
}

func detectGraphTraversalIntent(query string) graphTraversalIntent {
	lower := strings.ToLower(query)
	switch {
	case containsAny(lower, "path", "chain", "connect", "connection", "between", "through", "via"):
		return graphTraversalPath
	case containsAny(lower, "impact", "impacted", "affected", "blast radius", "what breaks", "breaks if"):
		return graphTraversalImpact
	case containsAny(lower, "depends on", "dependency", "dependencies", "upstream", "downstream", "blocked by", "blocks", "uses", "owner", "owned by"):
		return graphTraversalExpand
	default:
		return graphTraversalDirect
	}
}

func graphMatchedEntities(query string, facts []graphFactRow) []string {
	lower := strings.ToLower(query)
	seen := make(map[string]struct{})
	type matchedEntity struct {
		name string
		pos  int // index where the entity name appears in the query
	}
	var matches []matchedEntity
	for _, fact := range facts {
		for _, entity := range []string{fact.Subject, fact.Object} {
			if entity == "" {
				continue
			}
			entityLower := strings.ToLower(entity)
			pos := strings.Index(lower, entityLower)
			if pos < 0 {
				continue
			}
			if _, ok := seen[entityLower]; ok {
				continue
			}
			seen[entityLower] = struct{}{}
			matches = append(matches, matchedEntity{name: entity, pos: pos})
		}
	}
	// Order endpoints by where they appear in the QUERY, not by the facts' DB
	// order. Facts arrive ordered by updated_at (SQLite second precision); when
	// seed/ingest writes straddle a one-second boundary their order flips, which
	// reversed the synthesized path direction non-deterministically across hosts
	// (a Windows CI runner produced "Postgres --uses--> ... --> Billing Service"
	// where macOS/Linux produced the forward path). Query order is stable and
	// matches the user's phrasing ("path between A and B" travels A -> B).
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].pos < matches[j].pos })
	entities := make([]string, len(matches))
	for i, m := range matches {
		entities[i] = m.name
	}
	return entities
}

// retrievalGraphMaxPathDepth caps path search at six hops. Longer paths are
// almost always noise for retrieval purposes and the bound keeps BFS cost
// tight.
const retrievalGraphMaxPathDepth = 6

// retrievalGraphMaxExpansionDepth keeps the impact/dependency chains
// readable. The KnowledgeGraph API supports deeper walks; callers that want
// them should use the API directly.
const retrievalGraphMaxExpansionDepth = 2

// retrievalGraphMaxEvidence caps the number of graph evidence items returned
// from a single retrieval pass.
const retrievalGraphMaxEvidence = 3

func buildGraphPathEvidence(facts []graphFactRow, start, goal string) []Evidence {
	// Path evidence only travels canonical directed-dependency edges
	// (depends_on / uses / blocks / blocked_by / causes / caused_by /
	// version_of / owned_by). The production ingestion path
	// (Manager.extractKnowledgeFacts) writes only those relations, so the
	// canonical set is a superset of anything that can land in the table.
	// Non-canonical rows, if they ever appear, are not treated as valid
	// dependency edges and the path search correctly returns nil rather
	// than fabricating a connection through an unrelated relation.
	graph := NewKnowledgeGraph(facts)
	edges := graph.ShortestPath(start, goal, retrievalGraphMaxPathDepth)
	if len(edges) == 0 {
		return nil
	}
	return []Evidence{graphPathEvidence(start, goal, edges)}
}

func buildGraphExpansionEvidence(facts []graphFactRow, seeds []string, reverse bool) []Evidence {
	if len(seeds) == 0 {
		return nil
	}
	graph := NewKnowledgeGraph(facts)
	var evidence []Evidence
	for _, seed := range seeds {
		var paths []GraphPath
		if reverse {
			paths = graph.Impact(seed, retrievalGraphMaxExpansionDepth)
		} else {
			paths = graph.Dependencies(seed, retrievalGraphMaxExpansionDepth)
		}
		for _, path := range paths {
			if len(path.Edges) == 0 {
				continue
			}
			evidence = append(evidence, graphChainEvidence(seeds[0], path.Edges, reverse))
			if len(evidence) >= retrievalGraphMaxEvidence {
				return evidence
			}
		}
	}
	return evidence
}

func graphPathEvidence(start, goal string, edges []graphEdge) Evidence {
	if len(edges) == 0 {
		return Evidence{}
	}
	parts := []string{start}
	score := 0.0
	ageDays := 0.0
	var ids []string
	for _, edge := range edges {
		parts = append(parts, fmt.Sprintf("--%s--> %s", edge.Fact.Relation, edge.To))
		score += edge.Fact.Confidence
		if edge.Fact.AgeDays > ageDays {
			ageDays = edge.Fact.AgeDays
		}
		ids = append(ids, edge.Fact.ID)
	}
	return Evidence{
		Content:        fmt.Sprintf("Path between %s and %s: %s", start, goal, strings.Join(parts, " ")),
		SourceTier:     TierRelationship,
		SourceID:       strings.Join(ids, ","),
		SourceTable:    "knowledge_facts",
		SourceLabel:    fmt.Sprintf("%s->%s", start, goal),
		SourceCategory: "graph_path",
		Outside:        edgesOutside(edges),
		Score:          score / float64(len(edges)),
		AgeDays:        ageDays,
		AuthorityScore: score / float64(len(edges)),
		RetrievalMode:  RetrievalGraph.String(),
	}
}

func graphChainEvidence(seed string, edges []graphEdge, reverse bool) Evidence {
	if len(edges) == 0 {
		return Evidence{}
	}
	label := "Dependency chain"
	if reverse {
		label = "Impact chain"
	}
	parts := []string{seed}
	score := 0.0
	ageDays := 0.0
	var ids []string
	for _, edge := range edges {
		parts = append(parts, fmt.Sprintf("--%s--> %s", edge.Fact.Relation, edge.To))
		score += edge.Fact.Confidence
		if edge.Fact.AgeDays > ageDays {
			ageDays = edge.Fact.AgeDays
		}
		ids = append(ids, edge.Fact.ID)
	}
	return Evidence{
		Content:        fmt.Sprintf("%s from %s: %s", label, seed, strings.Join(parts, " ")),
		SourceTier:     TierRelationship,
		SourceID:       strings.Join(ids, ","),
		SourceTable:    "knowledge_facts",
		SourceLabel:    seed,
		SourceCategory: "graph_chain",
		Outside:        edgesOutside(edges),
		Score:          score / float64(len(edges)),
		AgeDays:        ageDays,
		AuthorityScore: score / float64(len(edges)),
		RetrievalMode:  RetrievalGraph.String(),
	}
}

func graphQueryTokens(query string) []string {
	stopwords := map[string]struct{}{
		"the": {}, "and": {}, "for": {}, "with": {}, "that": {}, "this": {},
		"what": {}, "which": {}, "who": {}, "does": {}, "did": {}, "from": {},
		"have": {}, "has": {}, "into": {}, "than": {}, "when": {}, "where": {},
		"why": {}, "how": {}, "again": {}, "keep": {}, "give": {}, "latest": {},
		"current": {}, "plan": {}, "debug": {}, "issue": {}, "error": {},
	}

	normalized := strings.ToLower(query)
	replacer := strings.NewReplacer("?", " ", ".", " ", ",", " ", ":", " ", ";", " ", "/", " ", "-", " ")
	normalized = replacer.Replace(normalized)
	fields := strings.Fields(normalized)

	seen := make(map[string]struct{}, len(fields))
	tokens := make([]string, 0, len(fields))
	for _, field := range fields {
		if len(field) < 3 {
			continue
		}
		if _, stop := stopwords[field]; stop {
			continue
		}
		if _, exists := seen[field]; exists {
			continue
		}
		seen[field] = struct{}{}
		tokens = append(tokens, field)
	}
	return tokens
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// edgesOutside names the outside source of a path or chain: the first edge from outside text. One
// such edge makes the whole summary outside text, since it repeats that edge.
func edgesOutside(edges []graphEdge) string {
	for _, e := range edges {
		if e.Fact.Outside != "" {
			return e.Fact.Outside
		}
	}
	return ""
}

// scanKnowledgeFacts reads the newest GraphScanRows typed facts of pool.
func (mr *Retriever) scanKnowledgeFacts(ctx context.Context, pool db.SearchPool) []graphFactRow {
	scopeSQL, scopeArgs := scopeClause(ctx, "knowledge_facts", "knowledge_facts")
	poolSQL, poolArgs := db.PoolFilterClause("", "", pool)
	rows, err := mr.store.QueryContext(ctx,
		`SELECT id, subject, relation, object, confidence,
		        julianday('now') - julianday(updated_at) AS age_days, `+db.KnowledgeFactOutsideSQL("knowledge_facts")+`
		 FROM knowledge_facts
		 WHERE 1=1`+poolSQL+scopeSQL+`
		 ORDER BY updated_at DESC, confidence DESC LIMIT ?`, withLimit(append(poolArgs, scopeArgs...), mr.config.Settings.GraphScanRows)...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var facts []graphFactRow
	for rows.Next() {
		var fact graphFactRow
		if rows.Scan(&fact.ID, &fact.Subject, &fact.Relation, &fact.Object, &fact.Confidence, &fact.AgeDays, &fact.Outside) != nil {
			continue
		}
		facts = append(facts, fact)
	}
	return facts
}

// outsideScaled is score, times w for a fact from outside text.
func outsideScaled(f graphFactRow, score, w float64) float64 {
	if f.Outside != "" {
		return score * w
	}
	return score
}
