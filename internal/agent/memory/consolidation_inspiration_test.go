package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

type stubInspirationExtractor struct {
	reply  string
	calls  int
	system string
	user   string
}

func (s *stubInspirationExtractor) ExtractFacts(_ context.Context, req FactRequest) (FactCall, error) {
	s.calls++
	s.system = req.System
	s.user = req.User
	return FactCall{Model: "test-model", Response: s.reply}, nil
}

func TestPhaseInspirationReflection_GroundedIdeasDeduplicatedAndYieldsWhenBusy(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		VALUES ('fact-1', 'travel', 'return_flight', 'Return flight from Madeira leaves Sunday at 14:20', 0.9, 'active')`)
	if err != nil {
		t.Fatal(err)
	}

	extractor := &stubInspirationExtractor{
		reply: `{
			"ideas": [
				{
					"title": "Remind about airport transfer",
					"rationale": "Return flight is Sunday at 14:20 and no transfer is booked yet.",
					"next_step": "Offer to schedule a taxi pickup for 11:30 Sunday.",
					"evidence": ["semantic_memory:fact-1", "semantic_memory:hallucinated-id"]
				},
				{
					"title": "Ungrounded idea must be dropped",
					"rationale": "Invented evidence only.",
					"next_step": "Should never persist.",
					"evidence": ["semantic_memory:does-not-exist"]
				}
			]
		}`,
	}

	// 1. Yields when a turn is in flight (zero LLM calls).
	busy := &ConsolidationPipeline{
		FactExtraction: core.MemoryFactExtractionConfig{}.Settings(),
		Inspiration:    core.MemoryInspirationConfig{}.Settings(),
		FactExtractor:  extractor,
		TurnBusy:       func() bool { return true },
	}
	if n := busy.phaseInspirationReflection(ctx, store); n != 0 || extractor.calls != 0 {
		t.Fatalf("expected yield while busy: n=%d calls=%d", n, extractor.calls)
	}

	// 2. Idle run writes only the grounded idea, stripping the hallucinated ref.
	idle := &ConsolidationPipeline{FactExtractor: extractor,
		FactExtraction: core.MemoryFactExtractionConfig{}.Settings(),
		Inspiration:    core.MemoryInspirationConfig{}.Settings()}
	if n := idle.phaseInspirationReflection(ctx, store); n != 1 {
		t.Fatalf("expected 1 grounded idea written, got %d", n)
	}
	pending, err := db.NewInspirationRepository(store).PendingInspirationIdeas(ctx, 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 pending idea, got %+v err=%v", pending, err)
	}
	if len(pending[0].EvidenceRefs) != 1 || pending[0].EvidenceRefs[0] != "semantic_memory:fact-1" {
		t.Fatalf("hallucinated evidence ref must be stripped, got %v", pending[0].EvidenceRefs)
	}

	// 3. Second run with identical output deduplicates and writes 0 new ideas.
	if n := idle.phaseInspirationReflection(ctx, store); n != 0 {
		t.Fatalf("expected deduplication on repeat idea, got %d", n)
	}
}

// The operator's memory.inspiration.ideas_per_run must bound both what the model is asked for and
// what is kept. A prompt that asks for more than the parser keeps wastes model time; a parser that
// keeps more than asked lets a verbose model flood the agency queue.
func TestPhaseInspirationReflection_IdeasPerRunBoundsPromptAndStore(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		VALUES ('fact-1', 'travel', 'flight', 'Flight leaves Sunday at 14:20', 0.9, 'active')`); err != nil {
		t.Fatal(err)
	}
	idea := func(n string) string {
		return `{"title":"idea ` + n + `","rationale":"r","next_step":"step ` + n + `","evidence":["semantic_memory:fact-1"]}`
	}
	extractor := &stubInspirationExtractor{reply: `{"ideas":[` + idea("1") + `,` + idea("2") + `,` + idea("3") + `]}`}
	p := &ConsolidationPipeline{FactExtractor: extractor,
		FactExtraction: core.MemoryFactExtractionConfig{}.Settings(),
		Inspiration:    core.MemoryInspirationConfig{IdeasPerRun: 2}.Settings()}
	if n := p.phaseInspirationReflection(ctx, store); n != 2 {
		t.Fatalf("ideas_per_run 2 stored %d ideas", n)
	}
	if !strings.Contains(extractor.system, "at most 2 ") {
		t.Fatalf("the prompt does not ask for at most 2 ideas:\n%s", extractor.system)
	}
}

func TestInspirationDedupHash_IgnoresNextStepRewording(t *testing.T) {
	h1 := inspirationDedupHash("Confirm Dietary Constraints", "Ask the user about dietary restrictions.")
	h2 := inspirationDedupHash("  confirm   dietary constraints ", "Ask the user to specify their dietary restrictions for future recommendations.")
	if h1 != h2 {
		t.Fatalf("reworded next_step for the same title produced different hashes: %q vs %q", h1, h2)
	}
}

func TestPhaseInspirationReflection_SkipsUnchangedInputsAndBacklogCap(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		VALUES ('fact-1', 'travel', 'flight', 'Flight leaves Sunday at 14:20', 0.9, 'active')`); err != nil {
		t.Fatal(err)
	}
	calls := 0
	p := &ConsolidationPipeline{
		FactExtractor: &fakeExtractor{replyFor: func(string) string {
			calls++
			return `{"ideas":[{"title":"Confirm flight time","rationale":"r","next_step":"Check airline","evidence":["semantic_memory:fact-1"]}]}`
		}},
		FactExtraction: core.MemoryFactExtractionConfig{}.Settings(),
		Inspiration:    core.MemoryInspirationConfig{MaxPendingIdeas: 5}.Settings(),
	}
	if n := p.phaseInspirationReflection(ctx, store); n != 1 {
		t.Fatalf("first run stored %d ideas, want 1", n)
	}
	if calls != 1 {
		t.Fatalf("first run calls = %d, want 1", calls)
	}

	// Second run with identical inputs must skip the LLM call completely.
	if n := p.phaseInspirationReflection(ctx, store); n != 0 {
		t.Fatalf("unchanged second run stored %d ideas, want 0", n)
	}
	if calls != 1 {
		t.Fatalf("unchanged second run still invoked LLM: calls=%d, want 1", calls)
	}

	// Adding a new fact changes inputs, but hitting MaxPendingIdeas=1 must also skip the LLM call.
	if _, err := store.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		VALUES ('fact-2', 'travel', 'hotel', 'Hotel check-in at 15:00', 0.9, 'active')`); err != nil {
		t.Fatal(err)
	}
	p.Inspiration.MaxPendingIdeas = 1
	if n := p.phaseInspirationReflection(ctx, store); n != 0 {
		t.Fatalf("backlog-capped run stored %d ideas, want 0", n)
	}
	if calls != 1 {
		t.Fatalf("backlog-capped run still invoked LLM: calls=%d, want 1", calls)
	}
}
