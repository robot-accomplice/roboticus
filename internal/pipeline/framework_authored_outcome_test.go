// Code organization: part of package pipeline's tests, split by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"testing"

	"kopos/testutil"
)

// frameworkAuthoredExecutor stands in for the loop's honest-limitation fallbacks: the FRAMEWORK
// composes the turn's text and marks the session, then finalization runs NORMALLY. That normal
// finalize is the path under test; the guard-exhaustion path already reported itself.
type frameworkAuthoredExecutor struct {
	content string
}

func (e *frameworkAuthoredExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	session.MarkAnswerFrameworkAuthored()
	session.AddAssistantMessage(e.content, nil)
	return e.content, 1, nil
}

// A framework-authored answer that finalizes on the NORMAL path must reach the caller marked as
// framework-authored, on both markers.
//
// WHY IT MATTERS. ResponseRejected and ContentOrigin are what a consumer reads to know the model
// did not write this text: the API surface, and every grading gate downstream of it. The loop's
// honest-limitation fallbacks do not fail the turn, so they finalize exactly like a model answer
// and arrived carrying neither marker. A grading gate then scored the framework's own "I could not
// do this" as if the model had said it (KOP-189 (#437)).
//
// The wire is one OR on each marker inside finalizeStandardResponse, and nothing exercised it end
// to end: the Session-level tests stop at the mark, and the Outcome-level tests build the Outcome
// by hand. Drop either OR and this test goes red.
func TestPipeline_FrameworkAuthoredAnswerCarriesBothMarkers(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &frameworkAuthoredExecutor{content: "I could not complete this request and did not want to guess at an answer."}
	pipe := New(PipelineDeps{Store: store, Executor: exec})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Summarize what you found about the quarterly figures.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.Content != exec.content {
		t.Fatalf("content = %q, want the framework-authored text %q", outcome.Content, exec.content)
	}
	if !outcome.ResponseRejected {
		t.Fatal("ResponseRejected = false for a framework-authored answer: a consumer cannot tell this text from a model answer")
	}
	if outcome.ContentOrigin != ContentOriginFrameworkFailureNotice {
		t.Fatalf("ContentOrigin = %q, want %q", outcome.ContentOrigin, ContentOriginFrameworkFailureNotice)
	}
}

// The control: a MODEL answer through the same finalize must carry NEITHER marker, so the test
// above is asserting the wire rather than a constant. Marking every turn framework-authored would
// be just as wrong in the other direction: it would tell every grading gate to discount real model
// output.
func TestPipeline_ModelAnswerCarriesNoFrameworkMarkers(t *testing.T) {
	store := testutil.TempStore(t)
	exec := &stubExecutor{response: "The quarterly figures rose by four percent against the prior quarter."}
	pipe := New(PipelineDeps{Store: store, Executor: exec})

	outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{
		Content: "Summarize what you found about the quarterly figures.",
		AgentID: "test",
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if outcome.ResponseRejected {
		t.Fatal("ResponseRejected = true for a model answer")
	}
	if outcome.ContentOrigin != "" {
		t.Fatalf("ContentOrigin = %q, want empty for a model answer", outcome.ContentOrigin)
	}
}
