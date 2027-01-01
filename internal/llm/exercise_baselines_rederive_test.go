package llm

import (
	"testing"

	"roboticus/internal/db"
)

// TestDeriveIntentBaselinesFromScorecard verifies the re-derive seam (F1):
// the operator can regenerate cold-start priors from REAL through-framework
// scorecard evidence after a wholesale re-run, instead of hand-editing the
// hardcoded folklore numbers. The derived baselines must reflect the recorded
// per-(model, intent) averages verbatim, clamped to [0,1].
func TestDeriveIntentBaselinesFromScorecard(t *testing.T) {
	entries := []db.ExerciseScorecardEntry{
		{Model: "ollama/qwen2.5:32b", IntentClass: "CODING", AvgQuality: 0.42, Count: 3},
		{Model: "ollama/qwen2.5:32b", IntentClass: "TOOL_USE", AvgQuality: 0.61, Count: 5},
		{Model: "deepseek/chat", IntentClass: "CODING", AvgQuality: 0.88, Count: 4},
	}

	derived := DeriveIntentBaselinesFromScorecard(entries)

	got := map[string]float64{}
	for _, b := range derived {
		got[b.Model+"|"+b.IntentClass] = b.Quality
	}
	if q := got["ollama/qwen2.5:32b|CODING"]; q != 0.42 {
		t.Fatalf("qwen CODING prior = %.2f, want recorded 0.42 (not folklore)", q)
	}
	if q := got["ollama/qwen2.5:32b|TOOL_USE"]; q != 0.61 {
		t.Fatalf("qwen TOOL_USE prior = %.2f, want recorded 0.61", q)
	}
	if q := got["deepseek/chat|CODING"]; q != 0.88 {
		t.Fatalf("deepseek CODING prior = %.2f, want recorded 0.88", q)
	}
	if len(derived) != 3 {
		t.Fatalf("derived baselines = %d, want 3 (one per scorecard row): %#v", len(derived), derived)
	}
}

// TestDeriveIntentBaselinesFromScorecard_SkipsUnusableRows ensures the seam
// only snapshots rows that represent genuine evidence: zero-count rows and
// non-canonical intent labels are dropped, and quality is clamped to [0,1] so
// a corrupt aggregate cannot poison a regenerated prior.
func TestDeriveIntentBaselinesFromScorecard_SkipsUnusableRows(t *testing.T) {
	entries := []db.ExerciseScorecardEntry{
		{Model: "m", IntentClass: "CODING", AvgQuality: 0.5, Count: 0},     // no evidence
		{Model: "m", IntentClass: "NONSENSE", AvgQuality: 0.5, Count: 2},   // not a canonical intent
		{Model: "m", IntentClass: "TOOL_USE", AvgQuality: 1.4, Count: 2},   // over-range -> clamp to 1
		{Model: "", IntentClass: "CODING", AvgQuality: 0.5, Count: 2},      // blank model
		{Model: "m", IntentClass: "EXECUTION", AvgQuality: -0.2, Count: 2}, // under-range -> clamp to 0
	}

	derived := DeriveIntentBaselinesFromScorecard(entries)

	got := map[string]float64{}
	for _, b := range derived {
		got[b.Model+"|"+b.IntentClass] = b.Quality
	}
	if _, ok := got["m|CODING"]; ok {
		t.Fatalf("zero-count row leaked into derived priors: %#v", derived)
	}
	if _, ok := got["m|NONSENSE"]; ok {
		t.Fatalf("non-canonical intent leaked into derived priors: %#v", derived)
	}
	if q, ok := got["m|TOOL_USE"]; !ok || q != 1.0 {
		t.Fatalf("over-range quality not clamped to 1.0: got %.2f ok=%v", q, ok)
	}
	if q, ok := got["m|EXECUTION"]; !ok || q != 0.0 {
		t.Fatalf("under-range quality not clamped to 0.0: got %.2f ok=%v", q, ok)
	}
	if len(derived) != 2 {
		t.Fatalf("derived = %d, want 2 usable rows: %#v", len(derived), derived)
	}
}
