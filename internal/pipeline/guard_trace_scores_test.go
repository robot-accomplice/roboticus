package pipeline

import (
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/trace"
	"testing"
)

// A guard verdict that rests on semantic scores cannot be root-caused unless the
// trace records the scores the guards saw. On loyd every margin read 0 for a whole
// process (stale centroids), and no trace showed it. The guard chain result must
// carry the scores, and the guard trace must record them.
func TestGuardTrace_RecordsSemanticScores(t *testing.T) {
	ctx := &guards.GuardContext{}
	result := guards.NewGuardChain().ApplyFullWithContext("I sent the email.", ctx)
	if result.SemanticScores == nil {
		t.Fatal("ApplyResult carries no semantic scores; the trace cannot show what the guards saw")
	}

	tr := trace.NewTraceRecorder()
	tr.BeginSpan("guards")
	trace.AnnotateGuardTrace(tr, nil, "full", 0, result.SemanticScores)
	if tr.MetadataValue(trace.TraceNSGuard+".semantic_scores") == nil {
		t.Fatal("guard trace has no semantic_scores annotation")
	}
}
