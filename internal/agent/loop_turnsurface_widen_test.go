// Code organization: part of package agent, split by responsibility to honor the ~500-line cap.
//
// These tests cover surfaceWidenAllowed, the KOP-419 gate on model-initiated widening. The
// ranked cases are controls: without them a frozen assertion passes whenever the predicate
// returns false for every input.
package agent

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

// WHY: a ranked surface came from the embedding pruner, so an absent tool is a pruning
// accident and the hydration paths exist to recover from it. The gate must not touch that
// path, or a weak model is dead-ended on exactly the failure auto-hydrate was added for.
func TestSurfaceWidenAllowed_RankedSurfaceMayWiden(t *testing.T) {
	sess := NewSession("sess-widen-ranked", "agent-1", "TestBot")
	if !surfaceWidenAllowed(sess) {
		t.Fatal("a ranked (unfrozen) surface must allow a mid-turn widen")
	}
}

// WHY: this is the whole point of the freeze. The catalog band is the WHOLE registry, so
// without this gate the model could widen any frozen surface to any registered tool by
// naming it, and the widened set is what the next think pass renders. The freeze would hold
// only until the model asked.
func TestSurfaceWidenAllowed_SealedFrozenSurfaceRefusesToWiden(t *testing.T) {
	sess := NewSession("sess-widen-sealed", "agent-1", "TestBot")
	sess.SetFrozenToolNames([]string{"read_inbox", "recall_memory"})
	if surfaceWidenAllowed(sess) {
		t.Fatal("a frozen surface that does not carry request_tools must refuse a mid-turn widen")
	}
}

// WHY: the freeze seals a surface, it does not take widening away from the operator.
// request_tools named in OS.toml [toolset] IS the operator declaring "this persona may
// widen itself". Without this case the change is a policy the operator cannot override.
func TestSurfaceWidenAllowed_OperatorDeclaredRequestToolsReopensTheSurface(t *testing.T) {
	sess := NewSession("sess-widen-open", "agent-1", "TestBot")
	sess.SetFrozenToolNames([]string{"read_inbox", agenttools.RequestToolsName})
	if !surfaceWidenAllowed(sess) {
		t.Fatalf("a frozen surface carrying %q must allow a mid-turn widen", agenttools.RequestToolsName)
	}
}
