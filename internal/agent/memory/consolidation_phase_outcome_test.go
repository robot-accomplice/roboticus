package memory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// WHY. On a live instance 79 of 94 curation runs promoted nothing, and the log could not say why.
// A run must record every step, and a step that changes nothing must say what it considered and
// why it did nothing, so the curve of curation over time can be read without a debugger.
func TestRun_RecordsEveryStepWithItsInputAndReason(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	// Two similar episodes (Jaccard 0.56: over the promotion grouping, under dedup): one short of a
	// promotion group, so promotion must say so.
	seedEpisodic(t, store, "ep-1", "fact", "the return flight leaves on friday morning", 5, nowStr())
	seedEpisodic(t, store, "ep-2", "fact", "the return flight leaves friday at nine", 5, nowStr())

	r := NewConsolidationPipeline().Run(ctx, store)

	byName := map[string]PhaseOutcome{}
	for _, ph := range r.Phases {
		byName[ph.Name] = ph
	}
	if len(r.Phases) < 16 {
		t.Fatalf("expected every step recorded, got %d: %+v", len(r.Phases), r.Phases)
	}
	promo, ok := byName[phaseEpisodicPromotionName]
	if !ok || promo.Input != 2 || promo.Changed != 0 || !strings.Contains(promo.Reason, "largest group 2") {
		t.Fatalf("promotion must report 2 inputs and why it promoted nothing: %+v", promo)
	}
	if d := byName[phaseEpisodeDistillationName]; d.Input < 0 || d.Reason == "" {
		t.Fatalf("distillation must report its input and why it promoted nothing: %+v", d)
	}

	var stored string
	if err := store.QueryRowContext(ctx, `SELECT phases_json FROM consolidation_log`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var back []PhaseOutcome
	if err := json.Unmarshal([]byte(stored), &back); err != nil || len(back) != len(r.Phases) {
		t.Fatalf("consolidation_log.phases_json does not hold the run's steps: %v %q", err, stored)
	}
}
