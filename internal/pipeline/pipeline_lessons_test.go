package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/testutil"
)

// A lesson changes how the agent acts for the principal, so only the operator's turns carry the
// block: a peer or a mail sender must not steer the agent with lessons meant for someone else. The
// block is set on every turn, retrieval or not, because it is part of the fixed head: a block that
// came and went with the retrieval strategy would cost the prompt cache on the turns between, and
// a block left over from an operator turn would reach the next sender.
func TestStageMemoryRetrieval_LessonsOnlyOnOperatorTurns(t *testing.T) {
	store := testutil.TempStore(t)
	if _, err := db.NewCorrectionRepository(store).CommitCorrection(context.Background(),
		db.CorrectionRecord{MessageID: "m1", SessionID: "s1", Status: db.CorrectionStatusOK},
		&db.Lesson{MessageID: "m1", SessionID: "s1", CorrectedAt: "2026-12-01 10:00:00", Situation: "When told to send an email", Lesson: "LESSON-SEND"}); err != nil {
		t.Fatal(err)
	}
	pipe := New(PipelineDeps{Store: store, LessonRecall: core.MemoryCorrectionCaptureConfig{}.Settings()})
	sess := NewSession("sess-lessons", "agent", "Agent")
	run := func(a core.AuthorityLevel) string {
		sess.Authority = a
		pc := &pipelineContext{session: sess, content: "No", tr: trace.NewTraceRecorder(), policy: turnpolicy.TurnEnvelopePolicy{AllowRetrieval: false}}
		pipe.stageMemoryRetrieval(context.Background(), pc)
		return sess.Lessons()
	}
	if got := run(core.AuthorityOperator); !strings.Contains(got, "LESSON-SEND") {
		t.Fatalf("an operator turn with retrieval off must still carry the lessons, got %q", got)
	}
	if got := run(core.AuthorityPeer); got != "" {
		t.Fatalf("a peer turn must carry no lessons, and none left from the turn before, got %q", got)
	}
}
