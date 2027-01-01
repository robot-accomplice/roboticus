package memory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func seedIdea(t *testing.T, store *db.Store, id, title, nextStep string) {
	t.Helper()
	if _, err := db.NewInspirationRepository(store).InsertIdea(context.Background(), db.InspirationIdeaRow{
		ID: id, Title: title, Rationale: "r", NextStep: nextStep,
		EvidenceRefs: []string{"semantic_memory:fact-1"}, DedupHash: inspirationDedupHash(title, nextStep),
	}); err != nil {
		t.Fatal(err)
	}
}

// Phase 3 item 7: an idea the principal rejects must lower the weight of its pattern. The
// reflection pass sees each recent decision with the principal's reason; without it the model
// proposes the rejected idea again in new words, and the acceptance curve cannot rise.
func TestPhaseInspirationReflection_ReadsPastDecisionsWithReasons(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		VALUES ('fact-1', 'travel', 'return_flight', 'Return flight leaves Sunday at 14:20', 0.9, 'active')`); err != nil {
		t.Fatal(err)
	}
	repo := db.NewInspirationRepository(store)
	seedIdea(t, store, "idea-taxi", "Book an airport taxi", "Book a taxi for Sunday")
	seedIdea(t, store, "idea-pending", "Still pending idea", "Do nothing yet")
	if err := repo.DecideIdea(ctx, "idea-taxi", "rejected", "I always take the train"); err != nil {
		t.Fatal(err)
	}

	extractor := &stubInspirationExtractor{reply: `{"ideas": []}`}
	p := &ConsolidationPipeline{FactExtractor: extractor,
		FactExtraction: core.MemoryFactExtractionConfig{}.Settings(),
		Inspiration:    core.MemoryInspirationConfig{}.Settings()}
	p.phaseInspirationReflection(ctx, store)

	if !strings.Contains(extractor.user, "## Past Proposals") ||
		!strings.Contains(extractor.user, "(rejected) Book an airport taxi: Book a taxi for Sunday. Reason: I always take the train") {
		t.Fatalf("reflection request lacks the rejected idea and its reason:\n%s", extractor.user)
	}
	if strings.Contains(extractor.user, "Still pending idea") {
		t.Fatal("a pending idea is not a decision and must not appear in Past Proposals")
	}
	if !strings.Contains(extractor.system, "Do not propose an idea like a rejected one") {
		t.Fatal("the prompt must tell the model what Past Proposals are for")
	}
}

// Past proposals are context, never evidence: an idea that cites only them is ungrounded.
func TestFormatReflectionInput_PastProposalsAreNotEvidence(t *testing.T) {
	_, valid := formatReflectionInput(db.ReflectionInputs{
		Past: []db.DecidedIdea{{Title: "t", NextStep: "n", Status: "accepted"}},
	}, 240)
	if len(valid) != 0 {
		t.Fatalf("past proposals added evidence refs: %v", valid)
	}
}

// Two requests deciding one idea must not both succeed; the second sees ErrIdeaNotPending.
func TestDecideIdea_OnlyAPendingIdeaCanBeDecided(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedIdea(t, store, "idea-1", "Title", "Step")
	repo := db.NewInspirationRepository(store)
	if err := repo.DecideIdea(ctx, "idea-1", "accepted", ""); err != nil {
		t.Fatal(err)
	}
	if err := repo.DecideIdea(ctx, "idea-1", "rejected", "late"); !errors.Is(err, db.ErrIdeaNotPending) {
		t.Fatalf("second decision err = %v, want ErrIdeaNotPending", err)
	}
	past, err := repo.RecentDecidedIdeas(ctx, 10)
	if err != nil || len(past) != 1 || past[0].Status != "accepted" {
		t.Fatalf("decided ideas = %+v err=%v, want the first decision kept", past, err)
	}
}

// The proposal message shows a short id; it must resolve to one idea, and a prefix that
// matches two must be refused rather than decide the wrong one.
func TestResolveIdeaID_ShortIDResolvesOrRefuses(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedIdea(t, store, "aaaa1111bbbb", "One", "s1")
	seedIdea(t, store, "aaaa2222cccc", "Two", "s2")
	repo := db.NewInspirationRepository(store)
	if id, err := repo.ResolveIdeaID(ctx, "aaaa1"); err != nil || id != "aaaa1111bbbb" {
		t.Fatalf("resolve = %q, %v", id, err)
	}
	if _, err := repo.ResolveIdeaID(ctx, "aaaa"); !errors.Is(err, db.ErrIdeaAmbiguous) {
		t.Fatalf("ambiguous prefix err = %v", err)
	}
	if _, err := repo.ResolveIdeaID(ctx, "a%"); !errors.Is(err, db.ErrIdeaNotFound) {
		t.Fatalf("non-hex prefix err = %v", err)
	}
}
