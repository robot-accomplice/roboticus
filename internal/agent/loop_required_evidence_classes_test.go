// Code organization: part of package agent, split by responsibility to honor the ~500-line cap.
package agent

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// PRE-RESPONSE shaping for a memory-action turn: the obligation is known before the call, so the
// read must happen on the FIRST inference rather than costing an extra round-trip to detect and
// re-ask. Post-response correction is the fallback, not the mechanism -- on a local model an extra
// round-trip is 150-350s and can put an otherwise-fine turn over its liveness budget.
func TestConstrainRequestToolsForMemoryActionPhase_ShapesTheFirstCall(t *testing.T) {
	sess := NewSession("sess-memory-shape", "agent-1", "TestBot")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationMemoryRead)})
	reg := NewToolRegistry()
	reg.Register(agenttools.NewMemoryRecallToolWithBatchMax(nil, 0))
	// Pruning dropped recall_memory from the surface: the shaper must pin it back, or the model is
	// told to call a tool it cannot see -- which is how narrated actions happen.
	req := &llm.Request{Tools: []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}}}}

	instruction, shaped, _ := constrainRequestToolsForMemoryActionPhase(sess, req, reg)
	if !shaped {
		t.Fatal("a memory_read obligation with no recall yet must shape the request")
	}
	if !strings.Contains(instruction, "recall_memory") {
		t.Fatalf("the directive must name the tool to call; got %q", instruction)
	}
	found := false
	for _, d := range req.Tools {
		if d.Function.Name == "recall_memory" {
			found = true
		}
	}
	if !found {
		t.Fatal("recall_memory must be PINNED into the request when pruning dropped it")
	}
}

// Once the read has happened the obligation is satisfied, so the shaper must stop steering --
// otherwise every later turn in the session is pushed at the memory tool it already used.
func TestConstrainRequestToolsForMemoryActionPhase_StopsOnceSatisfied(t *testing.T) {
	sess := NewSession("sess-memory-done", "agent-1", "TestBot")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationMemoryRead)})
	sess.AddToolResult("m-1", "recall_memory", "1. deadline is Friday", false)

	req := &llm.Request{Tools: []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}}}
	if _, shaped, _ := constrainRequestToolsForMemoryActionPhase(sess, req, NewToolRegistry()); shaped {
		t.Fatal("a turn that already read memory must not be steered to read it again")
	}
}

// A turn with no memory obligation is untouched: shaping is targeted, not ambient.
func TestConstrainRequestToolsForMemoryActionPhase_NoObligationNoShaping(t *testing.T) {
	sess := NewSession("sess-memory-none", "agent-1", "TestBot")
	req := &llm.Request{Tools: []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}}}}
	if _, shaped, _ := constrainRequestToolsForMemoryActionPhase(sess, req, NewToolRegistry()); shaped {
		t.Fatal("a turn with no memory_read obligation must not be shaped")
	}
	if len(req.Tools) != 1 {
		t.Fatalf("an unshaped request must not have its tools mutated; got %d", len(req.Tools))
	}
}
