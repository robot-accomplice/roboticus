package pipeline

import (
	"context"
	"strings"
	"testing"

	sessionpkg "roboticus/internal/session"
	"roboticus/testutil"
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
			tr:        NewTraceRecorder(),
			synthesis: TaskSynthesis{Intent: "question", RetrievalNeeded: true},
			policy:    TurnEnvelopePolicy{AllowRetrieval: true},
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

// TestVerificationRequiresGapAwareUncertainty_IndexDegraded: a degraded index is not
// proof of absence, so a non-derivable prompt must require the answer to hedge (block
// a confident false denial), while a prompt answerable without recall (arithmetic)
// stays unconstrained. WHY: RCA CC-3 — the model must not confidently deny memory when
// the empty result is really a gutted FTS index.
func TestVerificationRequiresGapAwareUncertainty_IndexDegraded(t *testing.T) {
	degraded := func(prompt, intent string) VerificationContext {
		return VerificationContext{
			UserPrompt:    prompt,
			Intent:        intent,
			HasGaps:       true,
			MemoryGapKind: sessionpkg.MemoryGapIndexDegraded,
		}
	}

	if !verificationRequiresGapAwareUncertainty(degraded("what do you remember about my preferences?", "question")) {
		t.Fatal("degraded index + non-derivable prompt must require gap-aware uncertainty")
	}
	if verificationRequiresGapAwareUncertainty(degraded("what is 2+2?", "question")) {
		t.Fatal("a prompt answerable without recall must not be constrained by a degraded index")
	}
}
