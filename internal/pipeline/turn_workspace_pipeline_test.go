package pipeline

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/testutil"
)

// workspaceRecordingExecutor records the workspace of the session the loop ran on, which is
// the workspace the turn's tools resolve against.
type workspaceRecordingExecutor struct {
	stubExecutor
	ran       bool
	workspace string
}

func (e *workspaceRecordingExecutor) RunLoop(ctx context.Context, session *Session) (string, int, error) {
	e.ran = true
	e.workspace = session.Workspace
	return e.stubExecutor.RunLoop(ctx, session)
}

// Through the whole pipeline: a turn workspace inside the root reaches the loop and is
// recorded on the trace; one outside the root stops the turn before any model call, so a
// caller cannot move the tool sandbox by setting it.
func TestRunPipeline_TurnWorkspaceReachesTheLoopOnlyInsideTheRoot(t *testing.T) {
	store := testutil.TempStore(t)
	root := t.TempDir()
	exec := &workspaceRecordingExecutor{stubExecutor: stubExecutor{response: "Listed the workspace and found the README fixture only."}}
	pipe := New(PipelineDeps{Store: store, Executor: exec, BGWorker: testutil.BGWorker(t, 4), Workspace: root})

	row := filepath.Join(root, "turn-0001-x")
	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{Content: "list the workspace", AgentID: "default", Workspace: row})
	if err != nil {
		t.Fatalf("RunPipeline with a turn workspace inside the root: %v", err)
	}
	if exec.workspace != row {
		t.Fatalf("loop ran in workspace %q, want the turn workspace %q", exec.workspace, row)
	}
	validation := findSpan(extractSpans(t, extractFullTrace(t, store, outcome.SessionID).StagesJSON), "validation")
	if got, _ := validation.Metadata["turn_workspace"].(string); got != row {
		t.Fatalf("validation span turn_workspace = %v, want %q recorded for triage", validation.Metadata["turn_workspace"], row)
	}

	refused := &workspaceRecordingExecutor{}
	pipe = New(PipelineDeps{Store: store, Executor: refused, BGWorker: testutil.BGWorker(t, 4), Workspace: root})
	outside := filepath.Join(filepath.Dir(root), "elsewhere")
	if _, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{Content: "list the workspace", AgentID: "default", Workspace: outside}); err == nil {
		t.Fatalf("RunPipeline accepted turn workspace %q outside the root %q", outside, root)
	}
	if refused.ran {
		t.Fatalf("the loop ran in %q: a refused turn workspace must stop the turn first", refused.workspace)
	}
}
