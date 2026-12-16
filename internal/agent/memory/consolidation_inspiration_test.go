package memory

import (
	"context"
	"testing"

	"kopos/internal/db"
	"kopos/testutil"
)

type stubInspirationExtractor struct {
	reply string
	calls int
}

func (s *stubInspirationExtractor) ExtractFacts(_ context.Context, _ FactRequest) (FactCall, error) {
	s.calls++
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
		FactExtractor: extractor,
		TurnBusy:      func() bool { return true },
	}
	if n := busy.phaseInspirationReflection(ctx, store); n != 0 || extractor.calls != 0 {
		t.Fatalf("expected yield while busy: n=%d calls=%d", n, extractor.calls)
	}

	// 2. Idle run writes only the grounded idea, stripping the hallucinated ref.
	idle := &ConsolidationPipeline{FactExtractor: extractor}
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
