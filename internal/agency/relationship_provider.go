package agency

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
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
	q relationshipSource
}

func NewRelationshipProvider(q relationshipSource) *RelationshipProvider {
	return &RelationshipProvider{q: q}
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

	var candidates []CandidateAction
	for _, c := range contacts {
		candidates = append(candidates, relationshipCandidate(c))
	}
	return candidates, nil
}

func relationshipCandidate(c core.AgencyDormantContactRow) CandidateAction {
	// "observe" is read-only (IsReadOnlyActionClass) AND has a targeted executor
	// (HasExecutor), so the D4 gate does not degrade it: it surfaces honestly
	// instead of falling through to an unbounded full-tool-surface turn. It is a
	// pure surfacing — no write/external/sensitive intent — so under always_ask it
	// is propose-only and it can NEVER auto-message anyone.
	return CandidateAction{
		ID:                 "relationship-observe-" + c.ID,
		Summary:            fmt.Sprintf("Consider reaching out to %s — last interaction %d days ago.", contactName(c), c.DormancyDays),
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
