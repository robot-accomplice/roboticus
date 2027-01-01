// Code organization: part of package pipeline's tests, split by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

// The control: a MODEL answer through the same finalize must carry NEITHER marker. Marking a model answer as
// framework-written would tell every grading gate to discount real model output.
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
