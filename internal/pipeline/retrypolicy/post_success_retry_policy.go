package retrypolicy

import (
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/pipeline/guards"
)

// ExecutionProgress captures whether the current turn has already made
// substantive tool-backed progress. Guard retry policy uses this
// to distinguish "the answer is a little ugly" from "the claimed work is not
// trustworthy yet".
type ExecutionProgress struct {
	SuccessfulToolResults    int
	SuccessfulArtifactWrites int
}

func ExecutionProgressFromGuardContext(ctx *guards.GuardContext) ExecutionProgress {
	if ctx == nil {
		return ExecutionProgress{}
	}
	var progress ExecutionProgress
	for _, tr := range ctx.ToolResults {
		if guards.ToolResultSignalsFailure(tr) {
			continue
		}
		progress.SuccessfulToolResults++
		if agenttools.WritesPersistentArtifact(tr.ToolName) {
			progress.SuccessfulArtifactWrites++
		}
	}
	return progress
}

func (p ExecutionProgress) HasSubstantiveExecutionProgress() bool {
	return p.SuccessfulToolResults > 0
}

type RetryDisposition struct {
	Allow  bool
	Reason string
}

// The live-web-evidence canned-MESSAGE builders (liveWebEvidenceBlockedOutcomeForGuardExhaustion,
// noSuccessfulWebReadToolCallBlocker, sourceDiscoveryToolSelected) were removed
// 2026-06-26 (all-in on shaping): guard exhaustion no longer substitutes a canned
// message. The web-evidence DETECTION helper (guardExhaustionIsLiveWebEvidenceGap)
// and the recovery/instruction helpers (failedSourceReadToolSummaries,
// selectedSourceReadTools) are retained — they feed RCA diagnostics and retry
// shaping, not a terminal canned substitution.
