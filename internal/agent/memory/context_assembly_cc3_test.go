package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// TestAssembleContext_EmptyCorpusRendersNoEvidence is the control: with a genuinely
// empty corpus, an empty retrieval is honestly "no evidence retrieved from any tier".
func TestAssembleContext_EmptyCorpusRendersNoEvidence(t *testing.T) {
	store := testutil.TempStore(t)
	ac := AssembleContext(context.Background(), store, "sess-empty", nil, "", "")
	if ac.GapKind != session.MemoryGapNoEvidence {
		t.Fatalf("gap kind = %q, want %q on an empty corpus", ac.GapKind, session.MemoryGapNoEvidence)
	}
	if !strings.Contains(ac.Gaps, "No evidence retrieved from any tier") {
		t.Fatalf("empty corpus should render the honest no-evidence gap, got %q", ac.Gaps)
	}
}

// TestAssembleContext_DarkCorpusRendersDegradedNotDenial is the RCA CC-3 fix: when
// retrieval is empty BUT the active corpus holds memories dark to FTS, the assembler
// must NOT render "no evidence retrieved from any tier" (which the model parrots as a
// confident "I have no memory of that"). It renders the degraded, recall_memory-
// pointing notice and classifies the gap as index-degraded so the verifier treats it
// as not-proof-of-absence.
func TestAssembleContext_DarkCorpusRendersDegradedNotDenial(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-dark', 'preference', 'k', 'the operator prefers systemic fixes', 0.9, 'active')`); err != nil {
		t.Fatal(err)
	}
	// Make it dark: delete the FTS leg the insert trigger created (the CC-3 decay defect).
	if _, err := store.ExecContext(ctx,
		`DELETE FROM memory_fts WHERE source_table='semantic_memory' AND source_id='sem-dark'`); err != nil {
		t.Fatal(err)
	}

	ac := AssembleContext(ctx, store, "sess-dark", nil, "", "")
	if ac.GapKind != session.MemoryGapIndexDegraded {
		t.Fatalf("gap kind = %q, want %q when active rows are dark to FTS", ac.GapKind, session.MemoryGapIndexDegraded)
	}
	if strings.Contains(ac.Gaps, "No evidence retrieved from any tier") {
		t.Fatalf("a degraded index must NOT assert absence; got %q", ac.Gaps)
	}
	if !strings.Contains(ac.Gaps, "temporarily degraded") || !strings.Contains(ac.Gaps, "recall_memory") {
		t.Fatalf("degraded gap should point at recall_memory without denying memory, got %q", ac.Gaps)
	}
}
