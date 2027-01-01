// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package retrypolicy

import (
	"roboticus/internal/pipeline/guards"
	"strings"
)

func DecideGuardRetryAfterProgress(result guards.ApplyResult, ctx *guards.GuardContext) RetryDisposition {
	if !result.RetryRequested {
		return RetryDisposition{Allow: false}
	}
	progress := ExecutionProgressFromGuardContext(ctx)
	if !progress.HasSubstantiveExecutionProgress() {
		return RetryDisposition{Allow: true}
	}

	for _, violation := range result.Violations {
		if guardRetryRemainsBlockingAfterProgress(violation) {
			return RetryDisposition{Allow: true}
		}
	}

	return RetryDisposition{
		Allow:  false,
		Reason: "turn already made substantive execution progress and the guard finding is narrative-only",
	}
}

func guardRetryRemainsBlockingAfterProgress(name string) bool {
	switch strings.TrimSpace(strings.SplitN(name, ":", 2)[0]) {
	// Only the surviving hard-safety guards remain. system_prompt_leak is absent
	// here exactly as it was before the deletion: behavior is unchanged.
	case "action_verification",
		"financial_action_truth",
		"tool_replay_leak":
		return true
	default:
		return false
	}
}

func GuardExhaustionMustFailClosed(violations []string) bool {
	for _, violation := range violations {
		switch strings.TrimSpace(strings.SplitN(violation, ":", 2)[0]) {
		case "action_verification",
			"financial_action_truth",
			"tool_replay_leak":
			return true
		}
	}
	return false
}
