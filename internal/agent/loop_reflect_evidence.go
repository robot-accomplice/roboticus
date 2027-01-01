// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func applyRequestControlsFromContext(ctx context.Context, req *llm.Request) {
	if req == nil {
		return
	}
	if override := core.ModelOverrideFromCtx(ctx); override != "" && strings.TrimSpace(req.Model) == "" {
		req.Model = override
	}
	if core.NoEscalateFromCtx(ctx) {
		req.NoEscalate = true
	}
	if timeout := core.ModelCallTimeoutFromCtx(ctx); timeout > 0 && req.ModelCallTimeout <= 0 {
		req.ModelCallTimeout = timeout
	}
}

// requiredActionProofPresent reports whether the session already holds proof for one required
// operation class. It is the single definition of "obligation met": reflection uses it to decide
// whether a draft may finalize, and requiredToolChoice uses it to stop forcing tool_choice=required
// once the obligation is met. Two definitions would let the request shaper force a tool call that
// reflection already counts as done, which leaves the model no legal final answer.
func requiredActionProofPresent(session *Session, operation string) bool {
	switch operation {
	case string(agenttools.OperationArtifactWrite):
		return sessionHasArtifactWriteEvidence(session)
	case string(agenttools.OperationWebRead):
		return sessionHasWebReadEvidence(session)
	case string(agenttools.OperationWebActuate):
		return sessionHasWebActuateEvidence(session)
	default:
		return sessionHasOperationEvidence(session, agenttools.OperationClass(operation))
	}
}

func sessionHasArtifactWriteEvidence(session *Session) bool {
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || !agenttools.WritesPersistentArtifact(msg.Name) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(msg.Content), "Error:") {
			continue
		}
		if _, ok := agenttools.ParseArtifactProof(msg.Metadata); ok {
			return true
		}
	}
	return false
}

func sessionHasWebReadEvidence(session *Session) bool {
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			continue
		}
		if toolMessageLooksFailed(msg.Content) || strings.TrimSpace(msg.Content) == "" {
			continue
		}
		// NOTE (audit Group C, C3 — intentionally NOT tightened): this stays lenient
		// (any non-empty non-failed web-read result counts) on purpose. The loop
		// deliberately lets a SUBSTANTIVE reflect answer finalize even on
		// status-only/weak evidence rather than spin forever demanding more (see
		// TestLoop_TEORReflectAnswerWinsOverToolCallPreludeAndStatusOnlyWebEvidence).
		// The "finalize on NOISE" failure mode the audit flagged is handled at the
		// answer level by finalizeContent's degenerate-rejection, not by forcing
		// continuation here.
		return true
	}
	return false
}

// sessionHasOperationEvidence reports whether this turn already ran a tool of the given operation
// class and got a usable result back. It is the generalization of sessionHasWebReadEvidence, which
// was already written as a class comparison; the only thing keeping the other proof obligations
// from being checked the same way was that nothing asked.
//
// WHY IT EXISTS (2026-08-07, KOP-93 (#326) baseline-primary RCA). The pipeline can require FIVE kinds of
// proof for a turn (artifact_write, web_read, memory_read, delegation, scheduling -- see
// requiredActionEvidenceForTurnPolicy), and the task_deferral guard enforces all of them
// generically. But the loop-side shaping predicate handled only the first two, so a memory_read,
// delegation or scheduling obligation was set, never shaped for, and could only be caught AFTER the
// turn finalized -- at which point the guard rejects the answer with no way to recover it. Measured:
// asked to review its memories, the model returned a fluent, structured "no proactive action is
// possible ... 146+ entries exist but contain no actionable patterns" with tool_call_count=0. It
// never read the memories it described. The guard caught the missing evidence and retried; the retry
// reproduced it, and the turn died with a framework error notice. A guard firing is a shaping gap.
func sessionHasOperationEvidence(session *Session, class agenttools.OperationClass) bool {
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || agenttools.OperationClassForName(msg.Name) != class {
			continue
		}
		if toolMessageLooksFailed(msg.Content) || strings.TrimSpace(msg.Content) == "" {
			continue
		}
		return true
	}
	return false
}

// sessionHasWebActuateEvidence reports whether the session holds at least one
// non-empty, non-failed browser-actuation tool result (KOP-83).
func sessionHasWebActuateEvidence(session *Session) bool {
	return sessionHasOperationEvidence(session, agenttools.OperationWebActuate)
}
