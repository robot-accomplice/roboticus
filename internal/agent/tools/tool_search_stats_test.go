package tools

import (
	"context"
	"slices"
	"testing"
)

// KOP-404 hid for a day because the trace recorded only the selected tools'
// scores: a 768-dim query against 128-dim descriptors scored every tool 0, and
// nothing in the trace showed the widths or the pruned tools' scores. The stats
// must carry the ranking inputs so a zero-score turn explains itself.
func TestSearchAndPrune_StatsRecordRankingInputs(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "send_email", TokenCost: 10, Embedding: []float32{0.9, 0.1, 0}},
		{Name: "web_search", TokenCost: 10, Embedding: []float32{0.1, 0.9}},
	}
	query := []float32{0.9, 0.1, 0}

	_, stats := SearchAndPrune(tools, query, ToolSearchConfig{TopK: 1, TokenBudget: 100})

	if stats.QueryDim != 3 {
		t.Fatalf("QueryDim = %d, want 3", stats.QueryDim)
	}
	if !slices.Equal(stats.DescriptorDims, []int{2, 3}) {
		t.Fatalf("DescriptorDims = %v, want the distinct widths [2 3] so a mismatch is visible", stats.DescriptorDims)
	}
	var names []string
	for _, r := range stats.Ranked {
		names = append(names, r.Name)
	}
	if !slices.Equal(names, []string{"send_email", "web_search"}) {
		t.Fatalf("Ranked = %v, want every ranked tool including the pruned one", names)
	}
}

// The trace must show the exact query text that was ranked: A(c) turned on the
// query carrying instruction boilerplate, and no recorded field showed it.
func TestSelectToolDefsWithCatalog_StatsRecordQuery(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&SendEmailTool{})

	_, _, stats := SelectToolDefsWithCatalog(context.Background(), reg, nil, "send it with me in CC", DefaultToolSearchConfig())

	if stats.Query != "send it with me in CC" {
		t.Fatalf("Query = %q, want the ranked query text", stats.Query)
	}
}
