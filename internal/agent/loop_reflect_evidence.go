// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"strings"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/llm"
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

func reflectionOpenIssueStillRequiresExecution(openIssues []string, session *Session) (bool, string) {
	for _, issue := range openIssues {
		trimmed := strings.TrimSpace(issue)
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "without code-side comparison evidence") ||
			strings.Contains(lower, "lacks code-side evidence") ||
			strings.Contains(lower, "missing code-side evidence") {
			if !sessionHasCodeSideEvidence(session) {
				return true, trimmed
			}
		}
	}
	return false, ""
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
	default:
		return sessionHasOperationEvidence(session, agenttools.OperationClass(operation))
	}
}

func reflectionMissingRequiredActionEvidence(session *Session, content string) (bool, string, map[string]any) {
	if session == nil {
		return false, "", nil
	}
	for _, required := range session.RequiredActionEvidence() {
		operation := strings.TrimSpace(required)
		switch operation {
		case string(agenttools.OperationArtifactWrite):
			proofPresent := requiredActionProofPresent(session, operation)
			blockerPresent := reflectionReportsConcreteActionBlock(content, session)
			if proofPresent || blockerPresent {
				continue
			}
			reason := "artifact-writing turn still lacks artifact-write proof; call the artifact-writing tool or report the concrete tool, policy, sandbox, provider, or filesystem blocker"
			return true, reason, requiredActionEvidenceDetails(session, operation, proofPresent, blockerPresent, true, reason)
		case string(agenttools.OperationWebRead):
			proofPresent := requiredActionProofPresent(session, operation)
			blockerPresent := reflectionReportsConcreteWebReadBlock(content, session)
			if proofPresent || blockerPresent {
				continue
			}
			reason := "live external-information turn still lacks web-read proof; call a selected web-read tool or report the concrete tool, policy, network, provider, or source blocker"
			return true, reason, requiredActionEvidenceDetails(session, operation, proofPresent, blockerPresent, true, reason)
		case "":
			continue
		default:
			// EVERY other obligation the pipeline can set -- memory_read, delegation, scheduling --
			// is shaped the same way, by operation class. Previously this switch stopped after the
			// two cases above, so those obligations were enforced by the task_deferral guard but
			// never shaped for: the turn finalized on a fluent, evidence-free draft and the guard
			// rejected it with nothing left to recover. Handling the default here means a new
			// obligation added to requiredActionEvidenceForTurnPolicy is shaped by construction
			// rather than silently unenforceable until someone notices a guard firing.
			proofPresent := requiredActionProofPresent(session, operation)
			blockerPresent := reflectionReportsConcreteActionBlock(content, session)
			if proofPresent || blockerPresent {
				continue
			}
			reason := fmt.Sprintf("this turn requires %s proof and still lacks it; call a selected %s tool "+
				"or report the concrete tool, policy, provider, or capability blocker", operation, operation)
			return true, reason, requiredActionEvidenceDetails(session, operation, proofPresent, blockerPresent, true, reason)
		}
	}
	return false, "", nil
}

func requiredActionEvidenceDetails(session *Session, operation string, proofPresent, blockerPresent, continueExecution bool, reason string) map[string]any {
	return map[string]any{
		"source":                "required_action_evidence",
		"required_operation":    operation,
		"selected_tool_names":   selectedToolNamesForOperation(session, operation),
		"proof_present":         proofPresent,
		"blocker_present":       blockerPresent,
		"continuation_decision": continueExecution,
		"reason":                reason,
	}
}

func selectedToolNamesForOperation(session *Session, operation string) []string {
	names := selectedToolNamesForTurnSurface(session)
	selected := make([]string, 0, len(names))
	for _, name := range names {
		if strings.TrimSpace(operation) == string(agenttools.OperationArtifactWrite) && agenttools.WritesPersistentArtifact(name) {
			selected = append(selected, name)
			continue
		}
		if agenttools.OperationClassForName(name) == agenttools.OperationClass(operation) {
			selected = append(selected, name)
		}
	}
	return selected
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

func reflectionReportsConcreteActionBlock(content string, session *Session) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if !containsAnyLower(lower, []string{
		"error", "failed", "denied", "blocked", "not allowed", "policy", "sandbox",
		"unavailable", "couldn't", "could not", "cannot", "can't",
	}) {
		return false
	}
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || !agenttools.WritesPersistentArtifact(msg.Name) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(msg.Content), "Error:") {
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

func reflectionReportsConcreteWebReadBlock(content string, session *Session) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if !containsAnyLower(lower, []string{
		"error", "failed", "denied", "blocked", "not allowed", "policy", "network",
		"dns", "lookup", "timeout", "timed out", "unauthorized", "captcha",
		"unavailable", "couldn't", "could not", "cannot", "can't",
	}) {
		return false
	}
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" || agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			continue
		}
		if toolMessageLooksFailed(msg.Content) || strings.TrimSpace(msg.Content) == "" {
			return true
		}
	}
	return false
}

func containsAnyLower(content string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(content, marker) {
			return true
		}
	}
	return false
}

func sessionHasCodeSideEvidence(session *Session) bool {
	if session == nil {
		return false
	}
	for _, msg := range session.Messages() {
		if msg.Role != "tool" {
			continue
		}
		if proof, ok := agenttools.ParseArtifactReadProof(msg.Metadata); ok && reflectionCodeEvidencePath(proof.Path) {
			return true
		}
		if proof, ok := agenttools.ParseInspectionProof(msg.Metadata); ok && reflectionCodeEvidencePath(proof.Path) {
			return true
		}
	}
	return false
}

func reflectionCodeEvidencePath(path string) bool {
	lower := strings.ToLower(strings.TrimSpace(path))
	if lower == "" {
		return false
	}
	if strings.HasSuffix(lower, ".go") ||
		strings.HasSuffix(lower, ".ts") ||
		strings.HasSuffix(lower, ".tsx") ||
		strings.HasSuffix(lower, ".js") ||
		strings.HasSuffix(lower, ".jsx") ||
		strings.HasSuffix(lower, ".py") ||
		strings.HasSuffix(lower, ".sh") {
		return true
	}
	return strings.Contains(lower, "/internal/") ||
		strings.Contains(lower, "/cmd/") ||
		strings.Contains(lower, "/testutil/") ||
		strings.Contains(lower, "/scripts/")
}
