// Code organization: part of package agent, split by responsibility to honor the ~500-line cap.
package agent

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

// EVERY proof obligation the pipeline can set must be shaped for, not just the two that happened to
// be implemented. requiredActionEvidenceForTurnPolicy can require artifact_write, web_read,
// memory_read, delegation or scheduling; the task_deferral guard enforces all five generically, but
// reflectionMissingRequiredActionEvidence handled only artifact_write and web_read. The other three
// were therefore set, never shaped for, and could only be caught AFTER the turn finalized -- at which
// point the guard rejects the answer and there is nothing left to recover.
//
// Measured (#326 baseline-primary soak, 2026-08-07): asked to review its memories, the model returned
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
