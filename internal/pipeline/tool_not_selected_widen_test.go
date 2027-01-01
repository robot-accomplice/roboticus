package pipeline

import (
	"context"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
)

// surfaceStarvedExecutor models the agent loop on a starved surface: on the FIRST
// RunLoop it "calls" a real registered tool the selected surface dropped — exactly
// what blockToolNotOnSurface records via NoteOffSurfaceRealToolBlocked — and
// returns a degraded answer with no guard violation. On the SECOND RunLoop (after
// the pipeline widened the envelope) it returns a satisfied answer.
type surfaceStarvedExecutor struct {
	calls            int
	blockedTool      string
	degradedAnswer   string
	satisfiedAnswer  string
	surfaceAtAttempt []int
}

func (e *surfaceStarvedExecutor) RunLoop(_ context.Context, sess *Session) (string, int, error) {
	e.calls++
	e.surfaceAtAttempt = append(e.surfaceAtAttempt, len(sess.SelectedToolDefs()))
	if e.calls == 1 {
		// The model wanted a real registered tool that was off the surface.
		sess.NoteOffSurfaceRealToolBlocked(e.blockedTool)
		return e.degradedAnswer, 1, nil
	}
	return e.satisfiedAnswer, 1, nil
}

// TestRetryWithGuardsDetailed_WidensOnRealToolNotSelected is the RED-first repro
// for the general tool-surface starvation bug. A turn on a light+expandable
// envelope where the model calls a real registered off-surface tool fires NO
// guard, so before the fix the retry loop returned after attempt 0 (the executor
// ran once, the surface never widened, the model stayed starved). After the fix
// the session signal drives the design's Expanded() widening retry whose surface
// includes the tool.
func TestRetryWithGuardsDetailed_WidensOnRealToolNotSelected(t *testing.T) {
	wideSurface := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "delete_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	}
	pruner := &countingPolicyPruner{
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return wideSurface, agenttools.ToolSearchStats{CandidatesSelected: len(wideSurface), EmbeddingStatus: "ok"}, nil
		},
	}
	pipe := New(PipelineDeps{Pruner: pruner})

	sess := session.New("sess-starved", "agent-1", "TestBot")
	sess.AddUserMessage("delete the temp files")
	// Light surface that DROPPED delete_file (the tool the model wants).
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
	})

	exec := &surfaceStarvedExecutor{
		blockedTool:     "delete_file",
		degradedAnswer:  "I can't do that on this surface.",
		satisfiedAnswer: "Deleted the temp files.",
	}
	light := turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightLight, LightweightToolSurface: true, MaxTools: 4, AllowRetryExpansion: true}

	policy := DefaultRetryPolicy()
	policy.ErrorOnExhaust = false
	run, err := retryWithGuardsDetailed(context.Background(), exec, sess, nil, policy, nil, nil,
		func() bool { return pipe.widenEnvelopeForToolNotSelected(context.Background(), sess, light, nil) })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exec.calls != 2 {
		t.Fatalf("executor calls = %d, want 2 (initial starved pass + widened retry)", exec.calls)
	}
	if run.Content != exec.satisfiedAnswer {
		t.Fatalf("final content = %q, want the satisfied answer after widening", run.Content)
	}
	if exec.surfaceAtAttempt[1] <= exec.surfaceAtAttempt[0] {
		t.Fatalf("retry surface (%d) must be wider than the starved surface (%d)", exec.surfaceAtAttempt[1], exec.surfaceAtAttempt[0])
	}
	names := map[string]bool{}
	for _, d := range sess.SelectedToolDefs() {
		names[d.Function.Name] = true
	}
	if !names["delete_file"] {
		t.Fatalf("widened surface must include the blocked tool delete_file; got %v", sess.SelectedToolDefs())
	}
}

// TestRetryWithGuardsDetailed_NoWidenForUnknownToolOnly confirms no regression:
// when NO real off-surface tool was signaled (e.g. only an unknown/spurious call
// was blocked, which never arms the signal), the widening retry does not fire and
// the loop returns after a single pass.
func TestRetryWithGuardsDetailed_NoWidenWithoutSignal(t *testing.T) {
	pruner := &countingPolicyPruner{
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}}}, agenttools.ToolSearchStats{CandidatesSelected: 1, EmbeddingStatus: "ok"}, nil
		},
	}
	pipe := New(PipelineDeps{Pruner: pruner})

	sess := session.New("sess-no-signal", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}}})
	// No NoteOffSurfaceRealToolBlocked => no signal.
	exec := &countingExecutor{results: []string{"done", "should-not-run"}}
	light := turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightLight, LightweightToolSurface: true, MaxTools: 4, AllowRetryExpansion: true}

	policy := DefaultRetryPolicy()
	policy.ErrorOnExhaust = false
	run, err := retryWithGuardsDetailed(context.Background(), exec, sess, nil, policy, nil, nil,
		func() bool { return pipe.widenEnvelopeForToolNotSelected(context.Background(), sess, light, nil) })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exec.calls != 1 {
		t.Fatalf("executor calls = %d, want 1 (no signal => no widening retry)", exec.calls)
	}
	if got := len(sess.SelectedToolDefs()); got != 1 {
		t.Fatalf("surface must be untouched without a signal; got %d tools", got)
	}
	_ = run
}

// TestRetryWithGuardsDetailed_NoWidenForFullEnvelope confirms a full /
// non-expandable envelope does NOT widen even when a real off-surface tool was
// signaled: a full envelope already exposes the broad surface, so there is
// nothing to widen and the surface must be left untouched.
func TestRetryWithGuardsDetailed_NoWidenForFullEnvelope(t *testing.T) {
	pruner := &countingPolicyPruner{}
	pipe := New(PipelineDeps{Pruner: pruner})

	sess := session.New("sess-full", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}}})

	exec := &surfaceStarvedExecutor{
		blockedTool:     "delete_file",
		degradedAnswer:  "I can't do that.",
		satisfiedAnswer: "should-not-run",
	}
	standard := turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard, AllowRetryExpansion: true}

	policy := DefaultRetryPolicy()
	policy.ErrorOnExhaust = false
	_, err := retryWithGuardsDetailed(context.Background(), exec, sess, nil, policy, nil, nil,
		func() bool { return pipe.widenEnvelopeForToolNotSelected(context.Background(), sess, standard, nil) })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exec.calls != 1 {
		t.Fatalf("a full/non-expandable envelope must not widen+retry; executor calls = %d, want 1", exec.calls)
	}
	if got := len(sess.SelectedToolDefs()); got != 1 {
		t.Fatalf("a full envelope's surface must be untouched; got %d tools", got)
	}
}
