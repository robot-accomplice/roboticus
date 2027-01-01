package comparisonview

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

func TestReadComparison_NilStore(t *testing.T) {
	out := ReadComparison(context.Background(), nil, nil)
	if out["measured_only"] != true {
		t.Error("measured_only must always be true (the surface is measured-only)")
	}
	models, ok := out["models"].([]any)
	if !ok || len(models) != 0 {
		t.Fatalf("nil store should yield empty models, got %v", out["models"])
	}
}

// Routable candidates must be surfaced (as the candidates list) so the frontend can show
// any without a measured row as "not yet measured" + exercisable — never hidden behind the
// "benchmark before you can see it" catch-22. With no scorecard evidence, every candidate
// is passed through and none is fabricated into a measured row.
func TestReadComparison_CandidatesSurfacedWhenUnscored(t *testing.T) {
	store := testutil.TempStore(t)
	cands := []string{"bundled-llama.cpp/qwen2.5", "ollama/newmodel"}
	out := ReadComparison(context.Background(), store, cands)

	got, ok := out["candidates"].([]string)
	if !ok || len(got) != 2 {
		t.Fatalf("candidates should be passed through for the frontend, got %v", out["candidates"])
	}
	models, _ := out["models"].([]map[string]any)
	if len(models) != 0 {
		t.Fatalf("no scorecard evidence -> no measured rows (no fabricated grades), got %d", len(models))
	}
}
