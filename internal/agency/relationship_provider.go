package agency

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/vecmath"
)

// relationshipSource is the narrow, consumer-declared port the relationship
// provider depends on: it receives typed rows, never *sql.Rows or raw SQL.
type relationshipSource interface {
	DormantContacts(ctx context.Context) ([]core.AgencyDormantContactRow, error)
}

// RelationshipProvider turns dormant relationship_memory entries into safe
// proactive candidates: a contact interacted with often but not recently becomes
// a "consider reaching out" SURFACING. It observes relationship memory only; it
// never messages anyone. The candidate is read-only (observe) and carries no
// write/external/sensitive intent, so under the default always_ask autonomy it is
// propose-only — the operator decides whether to act.
type RelationshipProvider struct {
	q        relationshipSource
	loops    openLoopSource
	embedder agencyEmbedder
}

func NewRelationshipProvider(q relationshipSource) *RelationshipProvider {
	return &RelationshipProvider{q: q}
}

// SetSemanticContext injects the open-loop source and embedder used to rank
// dormant contacts by semantic relevance to active open loops (KOP-42).
// Passing nil degrades gracefully to the repository's default order.
func (p *RelationshipProvider) SetSemanticContext(loops openLoopSource, embedder agencyEmbedder) {
	if p == nil {
		return
	}
	p.loops = loops
	p.embedder = embedder
}

func (p *RelationshipProvider) ProviderName() string {
	return "relationship"
}

func (p *RelationshipProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	if p == nil || p.q == nil || !contains(cfg.AllowedScopes, "relationship") {
		return nil, nil
	}

	contacts, err := p.q.DormantContacts(ctx)
	if err != nil {
		return nil, err
	}
	contacts = p.rankContactsSemantically(ctx, contacts)

	var candidates []CandidateAction
	for _, c := range contacts {
		candidates = append(candidates, relationshipCandidate(c))
	}
	return candidates, nil
}

func (p *RelationshipProvider) rankContactsSemantically(ctx context.Context, contacts []core.AgencyDormantContactRow) []core.AgencyDormantContactRow {
	if p.embedder == nil || p.loops == nil || len(contacts) <= 1 {
		return contacts
	}
	loops, err := p.loops.OpenLoops(ctx)
	if err != nil || len(loops) == 0 {
		return contacts
	}
	var loopVecs [][]float32
	for _, l := range loops {
		if vec, err := p.embedder.Embed(ctx, strings.TrimSpace(l.Content)); err == nil && len(vec) > 0 {
			loopVecs = append(loopVecs, vec)
		}
	}
	if len(loopVecs) == 0 {
		return contacts
	}
	type scored struct {
		row core.AgencyDormantContactRow
		sim float64
		idx int
	}
	ranked := make([]scored, len(contacts))
	for i, c := range contacts {
		best := -1.0
		if vec, err := p.embedder.Embed(ctx, contactName(c)); err == nil && len(vec) > 0 {
			for _, lv := range loopVecs {
				if sim := vecmath.CosineSimilarity(lv, vec); sim > best {
					best = sim
				}
			}
		}
		ranked[i] = scored{row: c, sim: best, idx: i}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].sim != ranked[j].sim {
			return ranked[i].sim > ranked[j].sim
		}
		return ranked[i].idx < ranked[j].idx
	})
	out := make([]core.AgencyDormantContactRow, len(contacts))
	for i, r := range ranked {
		out[i] = r.row
	}
	return out
}

func relationshipCandidate(c core.AgencyDormantContactRow) CandidateAction {
	// "observe" is read-only (IsReadOnlyActionClass) AND has a targeted executor
	// (HasExecutor), so the D4 gate does not degrade it: it surfaces honestly
	// instead of falling through to an unbounded full-tool-surface turn. It is a
	// pure surfacing — no write/external/sensitive intent — so under always_ask it
	// is propose-only and it can NEVER auto-message anyone.
	return CandidateAction{
		ID:                 "relationship-observe-" + c.ID,
		Summary:            fmt.Sprintf("Consider reaching out to %s: last interaction %d days ago.", contactName(c), c.DormancyDays),
		Scope:              "relationship",
		ActionClass:        "observe",
		MinimumAgencyLevel: core.AgencyLevelProactive,
		Risk:               "low",
		EvidenceRefs:       relationshipEvidenceRefs(c),
	}
}

func contactName(c core.AgencyDormantContactRow) string {
	if name := strings.TrimSpace(c.EntityName); name != "" {
		return name
	}
	return strings.TrimSpace(c.EntityID)
}

func relationshipEvidenceRefs(c core.AgencyDormantContactRow) []string {
	refs := []string{
		"relationship:" + c.ID,
		"entity_id:" + strings.TrimSpace(c.EntityID),
		fmt.Sprintf("interaction_count:%d", c.InteractionCount),
		fmt.Sprintf("dormancy_days:%d", c.DormancyDays),
	}
	if li := strings.TrimSpace(c.LastInteraction); li != "" {
		refs = append(refs, "last_interaction:"+li)
	}
	return refs
}
