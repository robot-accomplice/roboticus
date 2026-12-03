package pipeline

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/pipeline/tasksynth"
	"kopos/internal/pipeline/trace"
	"kopos/internal/pipeline/turnpolicy"
	"kopos/testutil"
)

// TestStageMemoryRetrieval_ActiveFallbackOnlyWhenRetrieveEmpty proves the RCA #1
// reorder: the working/ambient pre-render is now a FALLBACK, not an unconditional
// pre-Retrieve render that gets overwritten every turn. WHY: the old order ran a full
// AssembleContext().Format() only to discard it when Retrieve produced evidence
// (latency), yet a naive skip drops active working state on a retrieval-empty turn.
// The fallback must (a) NOT overwrite a real retrieval hit and (b) still fill when
// retrieval returned nothing.
func TestStageMemoryRetrieval_ActiveFallbackOnlyWhenRetrieveEmpty(t *testing.T) {
	run := func(result, active string) string {
		store := testutil.TempStore(t)
		pipe := New(PipelineDeps{Store: store, Retriever: &stubRetriever{result: result, active: active}})
		sess := NewSession("sess-reorder", "duncan", "Duncan")
		pc := &pipelineContext{
			session:   sess,
			content:   "what do you remember?",
			tr:        trace.NewTraceRecorder(),
			synthesis: tasksynth.TaskSynthesis{Intent: "question", RetrievalNeeded: true},
			policy:    turnpolicy.TurnEnvelopePolicy{AllowRetrieval: true},
		}
		pipe.stageMemoryRetrieval(context.Background(), pc)
		return sess.MemoryContext()
	}

	// (a) retrieval hit → active fallback suppressed (the de-dup win).
	if got := run("[Retrieved Evidence]\n- real hit", "[Working State]\n- ACTIVE-FALLBACK"); !strings.Contains(got, "real hit") || strings.Contains(got, "ACTIVE-FALLBACK") {
		t.Fatalf("retrieval hit must own MemoryContext with no active-fallback overwrite, got %q", got)
	}

	// (b) retrieval empty → active fallback still delivers working state.
	if got := run("", "[Working State]\n- ACTIVE-FALLBACK"); !strings.Contains(got, "ACTIVE-FALLBACK") {
		t.Fatalf("retrieval-empty turn must still receive active working state, got %q", got)
	}
}
