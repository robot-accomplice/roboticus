package memory

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

// placeEvidenceScore ranks a place like a new contact: relationship_memory's default trust.
const placeEvidenceScore = 0.5

// placeEvidence returns the places the query names, each with the latest facts that name it and
// the contacts and principal linked to it (dreaming plan F5). Places share the relationship tier:
// both are the entities memory knows.
// Entity rows and the facts that name them carry no scope tags, so under a scope filter it serves
// nothing (fail closed, as db.ScopeFilterClause does for a layer without tags).
func (mr *Retriever) placeEvidence(ctx context.Context, query string, mode RetrievalMode) []Evidence {
	if query == "" || mode == RetrievalRecency || len(ScopeFiltersFrom(ctx)) > 0 {
		return nil
	}
	repo := db.NewFactRepository(mr.store)
	places, err := repo.PlacesInText(ctx, query, mr.config.Settings.CandidateLimit)
	if err != nil {
		return nil
	}
	out := make([]Evidence, 0, len(places))
	for _, p := range places {
		line := fmt.Sprintf("%s: place, mentioned in %d facts", p.Name, p.Mentions)
		if ec, err := repo.PlaceContext(ctx, p.PlaceID, mr.config.Settings.EntityContextFacts); err == nil {
			line += entityContextText(ec, "linked")
		}
		out = append(out, Evidence{
			Content:        line,
			SourceTier:     TierRelationship,
			SourceID:       p.ID,
			SourceTable:    db.EntityTablePlace,
			SourceLabel:    "place:" + p.PlaceID,
			SourceCategory: "place",
			Score:          placeEvidenceScore,
			AgeDays:        p.AgeDays,
			AuthorityScore: placeEvidenceScore,
			RetrievalMode:  mode.String(),
		})
	}
	return out
}

// withContactContext adds to a contact line the latest facts that name the contact and its linked
// places. A contact from an @name mention has neither, and its line is unchanged.
// Under a scope filter it adds nothing: the facts carry no scope tags.
func (mr *Retriever) withContactContext(ctx context.Context, ev Evidence) Evidence {
	if ev.SourceTable != db.EntityTableContact || len(ScopeFiltersFrom(ctx)) > 0 {
		return ev
	}
	ec, err := db.NewFactRepository(mr.store).ContactContext(ctx, ev.SourceID, mr.config.Settings.EntityContextFacts)
	if err == nil {
		ev.Content += entityContextText(ec, "places")
	}
	return ev
}

func entityContextText(ec db.EntityContext, linksLabel string) string {
	var b strings.Builder
	if len(ec.Aliases) > 0 {
		b.WriteString("; also called: " + strings.Join(ec.Aliases, ", "))
	}
	if len(ec.Facts) > 0 {
		b.WriteString("; facts: " + strings.Join(ec.Facts, " "))
	}
	if len(ec.Links) > 0 {
		b.WriteString("; " + linksLabel + ": " + strings.Join(ec.Links, ", "))
	}
	return b.String()
}
