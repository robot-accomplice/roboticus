package pipeline

import (
	"context"
	"reflect"
	"testing"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turnpolicy"
)

type rotatingToolPruner struct {
	turns [][]llm.ToolDef
	calls int
}

func (r *rotatingToolPruner) PruneTools(_ context.Context, _ *Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
	idx := r.calls
	if idx >= len(r.turns) {
		idx = len(r.turns) - 1
	}
	r.calls++
	defs := r.turns[idx]
	return defs, agenttools.ToolSearchStats{CandidatesSelected: len(defs)}, nil
}

func makeTestToolDef(name string) llm.ToolDef {
	return llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: name}}
}

// Regression for GitHub #41: once a session has established its offered tool set,
// subsequent turns with different embedding-ranked tool orders or swaps must keep
// the prior tool list byte-identical so the prompt ledger does not discard the KV cache.
func TestApplyToolPolicy_PreservesSessionToolOrderAcrossTurns(t *testing.T) {
	sess := agent.NewSession("sess-stable-tools", "agent-1", "TestBot")
	t1 := []llm.ToolDef{makeTestToolDef("read_file"), makeTestToolDef("search_mail"), makeTestToolDef("http_fetch")}
	t2 := []llm.ToolDef{makeTestToolDef("http_fetch"), makeTestToolDef("read_inbox"), makeTestToolDef("read_file")}
	pruner := &rotatingToolPruner{turns: [][]llm.ToolDef{t1, t2}}
	pol := turnpolicy.TurnEnvelopePolicy{MaxTools: 3}

	if _, err := applyToolPolicy(context.Background(), pol, sess, pruner); err != nil {
		t.Fatalf("turn 1 applyToolPolicy: %v", err)
	}
	first := append([]llm.ToolDef(nil), sess.SelectedToolDefs()...)

	if _, err := applyToolPolicy(context.Background(), pol, sess, pruner); err != nil {
		t.Fatalf("turn 2 applyToolPolicy: %v", err)
	}
	second := sess.SelectedToolDefs()
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("tool set drifted across turns (breaks KV prefix cache):\n  turn 1: %+v\n  turn 2: %+v", first, second)
	}

	// A mid-session lightweight/conversational turn must not collapse the warm surface either.
	lightPol := turnpolicy.TurnEnvelopePolicy{LightweightToolSurface: true, MaxTools: 0}
	if _, err := applyToolPolicy(context.Background(), lightPol, sess, pruner); err != nil {
		t.Fatalf("conversational turn applyToolPolicy: %v", err)
	}
	if !reflect.DeepEqual(first, sess.SelectedToolDefs()) {
		t.Fatalf("mid-session lightweight turn collapsed warm tool surface: got %+v, want %+v", sess.SelectedToolDefs(), first)
	}
}

// Security invariant: a read-only confined session must still strip mutating tools
// even when the session had a prior warm tool surface.
func TestApplyToolPolicy_ReadOnlyStillFiltersWarmSurface(t *testing.T) {
	sess := agent.NewSession("sess-ro-tools", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{makeTestToolDef("read_file"), makeTestToolDef("write_file")})
	sess.SetReadOnlyToolSurface(true)
	pruner := &rotatingToolPruner{turns: [][]llm.ToolDef{{makeTestToolDef("read_file"), makeTestToolDef("write_file")}}}

	if _, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{MaxTools: 4}, sess, pruner); err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	for _, d := range sess.SelectedToolDefs() {
		if d.Function.Name == "write_file" {
			t.Fatal("read-only tool surface failed to strip write_file")
		}
	}
}
