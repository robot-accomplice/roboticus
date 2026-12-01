// Code organization: part of package pipeline's tests, split by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/pipeline/guards"
	"kopos/testutil"
)

// An autonomous turn that ends with nothing to say completes ONCE with the framework's honest
// denial instead of raising guard exhaustion at the scheduler. That substituted text is composed by
// the framework from recorded state, so it must reach the caller carrying the same two markers as
// every other framework-authored answer.
//
// WHY IT MATTERS. ResponseRejected and ContentOrigin are the only things a consumer reads to know
// the model did not write this text. `models exercise`, the soak scorecard and every grading gate
// downstream select on them. Without the mark, the framework's own "this scheduled task did not
// complete" is scored as model output, and a scheduled task that failed contributes a fabricated
// data point about model capability -- the same class of defect (a mechanism that exists but is not
// read by its consumer) that the rest of this release closed for every other path.
//
// The denial branch's own unit tests call honestAutonomousDenial directly and assert its prose, so
// they stay green with the mark deleted. Only a real autonomous turn driven through Run and read
// back off the Outcome pins the wire: delete session.MarkAnswerFrameworkAuthored() in
// recoverEmptyFinalResponse and this test goes red on both markers.
func TestPipeline_AutonomousDenialCarriesFrameworkAuthoredMarkers(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &emptyFinalExecutor{},
		Guards:   guards.DefaultGuardChain(),
	})

	cfg := PresetAPI()
	cfg.GuardSet = guards.GuardSetNone
	cfg.DecompositionGate = false
	cfg.DelegatedExecution = false
	cfg.PostTurnIngest = false
	cfg.NicknameRefinement = false
	cfg.TaskOperatingState = "test"

	outcome, err := pipe.Run(context.Background(), cfg, Input{
		Content:    "Record a tick for the quiet ticker schedule",
		AgentID:    "test-agent",
		Autonomous: true,
	})
	if err != nil {
		t.Fatalf("an autonomous turn with no answer must complete once with an honest denial, got: %v", err)
	}
	if outcome == nil {
		t.Fatal("outcome = nil, want the honest denial delivered to the scheduler")
	}
	if !strings.Contains(outcome.Content, "did not complete") {
		t.Fatalf("outcome.Content = %q, want the honest autonomous denial", outcome.Content)
	}
	if !outcome.ResponseRejected {
		t.Fatal("ResponseRejected = false: a grading gate cannot tell the framework's own denial from a model answer")
	}
	if outcome.ContentOrigin != ContentOriginFrameworkFailureNotice {
		t.Fatalf("ContentOrigin = %q, want %q", outcome.ContentOrigin, ContentOriginFrameworkFailureNotice)
	}
}
