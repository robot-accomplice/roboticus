package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/testutil"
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

// WHY. On a live instance (2026-12-09) a question about a fact stated in an earlier session got
// no memory at all: the first-turn gate chose strategy "none", and the trace held no
// memory_retrieval span, so nothing said why the turn had no memory. A skipped retrieval is a
// decision, and the dreaming plan measures recall from these records, so it must be recorded
// with its strategy and reason.
func TestStageMemoryRetrieval_RecordsWhyRetrievalWasSkipped(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store, Retriever: &stubRetriever{result: "should not be asked"}})
	pc := &pipelineContext{
		session:   NewSession("sess-skip", "duncan", "Duncan"),
		content:   "what time is our return flight",
		tr:        trace.NewTraceRecorder(),
		synthesis: tasksynth.TaskSynthesis{Intent: "task", RetrievalNeeded: false},
		policy:    turnpolicy.TurnEnvelopePolicy{AllowRetrieval: true},
	}
	pipe.stageMemoryRetrieval(context.Background(), pc)

	var span *trace.TraceSpan
	stages := pc.tr.Finish("t", "api").Stages
	for i := range stages {
		if stages[i].Name == "memory_retrieval" {
			span = &stages[i]
		}
	}
	if span == nil {
		t.Fatal("a skipped retrieval left no memory_retrieval span")
	}
	if span.Outcome != "skipped" || span.Metadata[trace.TraceNSRetrieval+".strategy"] != "none" ||
		span.Metadata[trace.TraceNSRetrieval+".reason"] == "" {
		t.Fatalf("the span must say the retrieval was skipped, with strategy and reason: %+v", span)
	}
}
