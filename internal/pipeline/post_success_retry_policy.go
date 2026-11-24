package pipeline

import (
	agenttools "kopos/internal/agent/tools"
)

// ExecutionProgress captures whether the current turn has already made
// substantive tool-backed progress. Guard and verifier retry policy use this
// to distinguish "the answer is a little ugly" from "the claimed work is not
// trustworthy yet".
type ExecutionProgress struct {
	SuccessfulToolResults    int
	SuccessfulArtifactWrites int
}

func executionProgressFromGuardContext(ctx *GuardContext) ExecutionProgress {
	if ctx == nil {
		return ExecutionProgress{}
	}
	var progress ExecutionProgress
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsFailure(tr) {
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
	// OperatorNote is what the OPERATOR is told when this disposition suppresses a real verifier
	// finding, appended to the delivered answer by markSuppressedVerifierConcern.
	//
	// It is a separate field from Reason on purpose. Reason is written for an RCA reading recorded
	// state ("would violate the R-TEOR-R boundary"); deriving operator-facing text from it would
	// mean matching on its wording, which is the technique this release removed from the loop.
	// Declaring the note here instead means a new suppression path cannot be added without stating
	// what the operator will see, so silence is not reachable by omission.
	//
	// Rule failing-loudly-requires-operator-visibility: recording a suppressed finding in
	// diagnostics is PULL, and assumes someone is looking. Turn 054fe3b7 recorded its suppression
	// correctly and the operator still saw a normal reply.
	OperatorNote string
	// ConcernAdjudicated marks a suppression that RESOLVED the verifier's doubt rather than
	// deferring on it: an adjudicator accepted the answer, or the finding was repaired from typed
	// evidence. Those answers are delivered unmarked, because there is no residual doubt to
	// disclose and a marker on a settled answer teaches the operator to ignore markers.
	//
	// A suppression sets EXACTLY ONE of this and OperatorNote. Two explicit fields rather than one
	// nullable note so that "say nothing" is always a decision a site made, never a field it
	// forgot.
	ConcernAdjudicated bool
}

// The live-web-evidence canned-MESSAGE builders (liveWebEvidenceBlockedOutcomeForGuardExhaustion,
// noSuccessfulWebReadToolCallBlocker, sourceDiscoveryToolSelected) were removed
// 2026-06-26 (all-in on shaping): guard exhaustion no longer substitutes a canned
// message. The web-evidence DETECTION helper (guardExhaustionIsLiveWebEvidenceGap)
// and the recovery/instruction helpers (failedSourceReadToolSummaries,
// selectedSourceReadTools) are retained — they feed RCA diagnostics and retry
// shaping, not a terminal canned substitution.
