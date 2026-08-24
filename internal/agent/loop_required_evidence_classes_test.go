// Code organization: part of package agent, split by responsibility to honor the ~500-line cap.
package agent

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
)

// EVERY proof obligation the pipeline can set must be shaped for, not just the two that happened to
// be implemented. requiredActionEvidenceForTurnPolicy can require artifact_write, web_read,
// memory_read, delegation or scheduling; the task_deferral guard enforces all five generically, but
// reflectionMissingRequiredActionEvidence handled only artifact_write and web_read. The other three
// were therefore set, never shaped for, and could only be caught AFTER the turn finalized -- at which
// point the guard rejects the answer and there is nothing left to recover.
//
// Measured (KOP-93 (#326) baseline-primary soak, 2026-08-07): asked to review its memories, the model returned
// a fluent, structured "no proactive action is possible ... 146+ entries exist but contain no
// actionable patterns" with tool_call_count=0 -- it never read the memories it described. The guard
// caught the missing memory_read evidence and retried; the retry reproduced it, and the turn died as
// a framework error notice. A guard firing is a shaping gap, so the shaping has to cover the same set
// the guard does.
func TestReflectionMissingRequiredActionEvidence_CoversEveryObligationClass(t *testing.T) {
	// The confabulated answer from the soak: substantive-sounding, and entirely unsupported.
	const confabulated = "Based on the current runtime context and memory state, no proactive action " +
		"is possible at this time. Episodic & Semantic Memory: 146+ entries exist but contain no " +
		"actionable patterns for immediate execution."

	for _, op := range []agenttools.OperationClass{
		agenttools.OperationMemoryRead,
		agenttools.OperationDelegation,
		agenttools.OperationScheduling,
	} {
		t.Run(string(op), func(t *testing.T) {
			sess := NewSession("sess-"+string(op), "agent-1", "TestBot")
			sess.SetRequiredActionEvidence([]string{string(op)})

			needed, reason, _ := reflectionMissingRequiredActionEvidence(sess, confabulated)
			if !needed {
				t.Fatalf("a %s obligation with no %s tool evidence must keep the turn executing; "+
					"letting it finalize hands the guard an answer it can only reject", op, op)
			}
			if !strings.Contains(reason, string(op)) {
				t.Fatalf("the reason must name the missing obligation so the continuation can act on "+
					"it; got %q", reason)
			}
		})
	}
}

// Evidence of the required class satisfies the obligation, so a turn that DID the work finalizes
// normally. Without this the fix would trade a confabulation for an infinite continuation loop.
func TestReflectionMissingRequiredActionEvidence_SatisfiedByRealToolEvidence(t *testing.T) {
	sess := NewSession("sess-memory-satisfied", "agent-1", "TestBot")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationMemoryRead)})
	sess.AddToolResult("m-1", "recall_memory", "1. project deadline is Friday\n2. prefers concise replies", false)

	if needed, reason, _ := reflectionMissingRequiredActionEvidence(sess, "Here is what I found in memory: ..."); needed {
		t.Fatalf("a turn that actually read memory must be allowed to finalize; got continuation: %q", reason)
	}
}

// A failed tool result is not evidence. Otherwise an error string would satisfy the obligation and
// the confabulation would finalize anyway, which is the defect wearing a different hat.
func TestReflectionMissingRequiredActionEvidence_FailedToolIsNotEvidence(t *testing.T) {
	sess := NewSession("sess-memory-failed", "agent-1", "TestBot")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationMemoryRead)})
	sess.AddToolResult("m-1", "recall_memory", "Error: recall failed", true)

	if needed, _, _ := reflectionMissingRequiredActionEvidence(sess, "no proactive action is possible"); !needed {
		t.Fatal("a FAILED memory read must not count as memory-read proof")
	}
}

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

	instruction, shaped := constrainRequestToolsForMemoryActionPhase(sess, req, reg)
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
	if _, shaped := constrainRequestToolsForMemoryActionPhase(sess, req, NewToolRegistry()); shaped {
		t.Fatal("a turn that already read memory must not be steered to read it again")
	}
}

// A turn with no memory obligation is untouched: shaping is targeted, not ambient.
func TestConstrainRequestToolsForMemoryActionPhase_NoObligationNoShaping(t *testing.T) {
	sess := NewSession("sess-memory-none", "agent-1", "TestBot")
	req := &llm.Request{Tools: []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}}}}
	if _, shaped := constrainRequestToolsForMemoryActionPhase(sess, req, NewToolRegistry()); shaped {
		t.Fatal("a turn with no memory_read obligation must not be shaped")
	}
	if len(req.Tools) != 1 {
		t.Fatalf("an unshaped request must not have its tools mutated; got %d", len(req.Tools))
	}
}
