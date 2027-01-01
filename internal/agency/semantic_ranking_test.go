package agency

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
)

type stubMemorySource struct {
	rows []core.AgencyMemoryRow
}

func (s stubMemorySource) ProactiveMemory(context.Context) ([]core.AgencyMemoryRow, error) {
	return s.rows, nil
}

func (s stubMemorySource) OpenLoops(context.Context) ([]core.AgencyMemoryRow, error) {
	return s.rows, nil
}

type stubRelationshipSource struct {
	rows []core.AgencyDormantContactRow
}

func (s stubRelationshipSource) DormantContacts(context.Context) ([]core.AgencyDormantContactRow, error) {
	return s.rows, nil
}

type stubSemanticEmbedder struct {
	fn func(string) []float32
}

func (e stubSemanticEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	return e.fn(text), nil
}

func TestMemoryProvider_RanksBySemanticRelevanceToUnresolvedQuestions(t *testing.T) {
	src := stubMemorySource{rows: []core.AgencyMemoryRow{
		{ID: "q1", EntryType: "unresolved_question", Content: "Who handles invoice approval?"},
		{ID: "m-unrelated", EntryType: "note", Content: "Office plant watering schedule"},
		{ID: "m-related", EntryType: "note", Content: "Finance sign-off workflow for vendor bills"},
	}}
	p := NewMemoryProvider(src)
	p.SetEmbedder(stubSemanticEmbedder{fn: func(s string) []float32 {
		lower := strings.ToLower(s)
		if strings.Contains(lower, "invoice") || strings.Contains(lower, "vendor bills") {
			return []float32{1, 0}
		}
		return []float32{0, 1}
	}})

	cfg := core.AgencyConfig{AllowedScopes: []string{"memory"}}
	got, err := p.Candidates(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if got[0].ID != "memory-diagnose-q1" || got[1].ID != "memory-summarize-m-related" || got[2].ID != "memory-summarize-m-unrelated" {
		t.Fatalf("unexpected semantic order: %v, %v, %v", got[0].ID, got[1].ID, got[2].ID)
	}
}

func TestRelationshipProvider_RanksDormantContactsByOpenLoopRelevance(t *testing.T) {
	relSrc := stubRelationshipSource{rows: []core.AgencyDormantContactRow{
		{ID: "c1", EntityName: "Alice Gardener", DormancyDays: 45},
		{ID: "c2", EntityName: "Bob Finance", DormancyDays: 20},
	}}
	loops := stubMemorySource{rows: []core.AgencyMemoryRow{
		{ID: "q1", EntryType: "unresolved_question", Content: "Pending quarterly budget review"},
	}}
	p := NewRelationshipProvider(relSrc)
	p.SetSemanticContext(loops, stubSemanticEmbedder{fn: func(s string) []float32 {
		lower := strings.ToLower(s)
		if strings.Contains(lower, "budget") || strings.Contains(lower, "finance") {
			return []float32{1, 0}
		}
		return []float32{0, 1}
	}})

	cfg := core.AgencyConfig{AllowedScopes: []string{"relationship"}}
	got, err := p.Candidates(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].ID != "relationship-observe-c2" {
		t.Fatalf("got[0].ID = %q, want relationship-observe-c2 (semantically aligned with open loop)", got[0].ID)
	}
}
