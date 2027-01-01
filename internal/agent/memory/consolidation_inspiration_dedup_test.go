package memory

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func TestIsDuplicateInspirationIdea_EvidenceAndJaccard(t *testing.T) {
	recent := []db.InspirationDedupCandidate{
		{
			Title:        "Review Roboticus Engine Code",
			NextStep:     "Read the files in ~/code/outrider/kopos-engine",
			EvidenceRefs: []string{"working_memory:baa955f7"},
		},
	}

	// Same evidence ref rephrased with a different title must be suppressed.
	if !isDuplicateInspirationIdea(db.InspirationDedupCandidate{
		Title:        "Analyze Roboticus Engine Code",
		NextStep:     "Inspect architecture",
		EvidenceRefs: []string{"working_memory:baa955f7"},
	}, recent, 0.45) {
		t.Fatal("rephrased idea citing only already-pitched evidence ref must be suppressed")
	}

	// Different evidence ref, but rephrased duplicate topic exceeding Jaccard threshold must be suppressed.
	if !isDuplicateInspirationIdea(db.InspirationDedupCandidate{
		Title:        "Analyze Roboticus Engine Code",
		NextStep:     "Read the files in ~/code/outrider/kopos-engine",
		EvidenceRefs: []string{"episodic_memory:ep-new"},
	}, recent, 0.45) {
		t.Fatal("rephrased idea with high token overlap must be suppressed")
	}

	// Distinct topic with distinct evidence must be allowed.
	if isDuplicateInspirationIdea(db.InspirationDedupCandidate{
		Title:        "Rotate TLS certificates",
		NextStep:     "Check certificate expiry on gateway host",
		EvidenceRefs: []string{"semantic_memory:fact-tls"},
	}, recent, 0.45) {
		t.Fatal("distinct idea with new evidence must not be suppressed")
	}
}

func TestPhaseInspirationReflection_SuppressesRephrasedAndStaleEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed one fresh semantic fact and one 30-day-old semantic fact.
	if _, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, updated_at)
		VALUES
			('fact-fresh', 'project', 'roboticus', 'Review Roboticus Engine Code', 0.9, 'active', datetime('now')),
			('fact-stale', 'project', 'old', 'Old December GitHub notification', 0.9, 'active', datetime('now', '-30 days'))`); err != nil {
		t.Fatal(err)
	}

	// Verify LoadReflectionInputs excludes the 30-day-old fact under default 7-day evidence_max_age_days.
	repo := db.NewInspirationRepository(store)
	inputs, err := repo.LoadReflectionInputs(ctx, 10, 10, 10, 3, 7)
	if err != nil {
		t.Fatalf("LoadReflectionInputs: %v", err)
	}
	if len(inputs.Facts) != 1 || inputs.Facts[0].Ref != "semantic_memory:fact-fresh" {
		t.Fatalf("expected only fresh fact, got %+v", inputs.Facts)
	}

	// Seed an existing pending idea citing fact-fresh.
	if _, err := repo.InsertIdea(ctx, db.InspirationIdeaRow{
		ID:           "idea-1",
		Title:        "Review Roboticus Engine Code",
		Rationale:    "Open loop",
		NextStep:     "Read kopos-engine files",
		EvidenceRefs: []string{"semantic_memory:fact-fresh"},
		DedupHash:    inspirationDedupHash("Review Roboticus Engine Code", ""),
	}); err != nil {
		t.Fatal(err)
	}

	// Reflection tries to re-propose a rephrased title citing the same evidence ref; must write 0 new ideas.
	extractor := &stubInspirationExtractor{
		reply: `{"ideas":[{"title":"Analyze Roboticus Engine Code","rationale":"Still open","next_step":"Inspect kopos-engine","evidence":["semantic_memory:fact-fresh"]}]}`,
	}
	p := &ConsolidationPipeline{
		FactExtractor:  extractor,
		FactExtraction: core.MemoryFactExtractionConfig{}.Settings(),
		Inspiration:    core.MemoryInspirationConfig{}.Settings(),
	}
	if written := p.phaseInspirationReflection(ctx, store); written != 0 {
		t.Fatalf("written = %d, want 0 (duplicate of pending idea must be suppressed)", written)
	}
}
