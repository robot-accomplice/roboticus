// Code organization: part of package pipeline, split from guard_retry.go (~500-line cap).
package pipeline

import (
	"kopos/internal/pipeline/guards"
	"strings"
)

// shouldDiscardRejectedAssistantForRetry decides whether a guard-rejected
// assistant message is dropped from the chain before the retry inference. The
// per-guard-name branch was removed with the behavioral guards it named
// (task_deferral, execution_truth): only the four hard-safety guards remain, so
// no violation can carry those names any more.
func shouldDiscardRejectedAssistantForRetry(policy RetryPolicy, result guards.ApplyResult, guardCtx *guards.GuardContext) bool {
	if !policy.PreserveChain {
		return true
	}
	if guardCtx == nil || len(guardCtx.RequiredActionEvidence) == 0 {
		return false
	}
	reason := strings.ToLower(strings.TrimSpace(result.RetryReason))
	return strings.Contains(reason, "without") &&
		(strings.Contains(reason, "evidence") || strings.Contains(reason, "proof"))
}

// retryInstructionForViolations returns the registered retry directive for the
// first violation that has one.
//
// The per-guard instruction builders that used to sit in front of this
// (artifact-write, memory-persistence, live-web-evidence and scheduler-inventory
// retries, plus the tool_choice=required forcing) were keyed entirely on the
// task_deferral and execution_truth guards. Those guards are gone, so every one
// of those branches was unreachable and was deleted rather than kept as a
// no-op: a shaping instruction that can never fire still costs a reader.
func retryInstructionForViolations(violations []string) string {
	for _, violation := range violations {
		name := strings.TrimSpace(strings.SplitN(violation, ":", 2)[0])
		if directive := GetRetryDirective(name); directive != nil && strings.TrimSpace(directive.Instruction) != "" {
			return directive.Instruction
		}
	}
	return "Please revise."
}

func applyGuardChainWithOptionalContext(chain *guards.GuardChain, content string, guardCtx *guards.GuardContext) guards.ApplyResult {
	if chain == nil || chain.Len() == 0 {
		return guards.ApplyResult{Content: content}
	}
	if guardCtx != nil {
		return chain.ApplyFullWithContext(content, guardCtx)
	}
	return chain.ApplyFull(content)
}

// evidenceProjectionContext clones a guard context for re-validating
// framework-projected evidence content, so provenance-sensitive guards (the
// raw-echo check) can distinguish projected evidence from model output.
func evidenceProjectionContext(ctx *guards.GuardContext) *guards.GuardContext {
	if ctx == nil {
		return nil
	}
	clone := *ctx
	clone.EvidenceProjectionPass = true
	return &clone
}
