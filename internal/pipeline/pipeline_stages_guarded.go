// Code organization: part of package pipeline, split from
// pipeline_stages_inference.go (~500-line file cap, ~120-line function cap).
package pipeline

import (
	"context"
	"errors"
	"time"

	"kopos/internal/agent"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/retrypolicy"
	"kopos/internal/pipeline/trace"
	"kopos/internal/pipeline/turndiag"
	"kopos/internal/pipeline/turnpolicy"
)

// guardedInference is what one guarded inference attempt produced: the model's
// content plus the guard-chain state the finalize path needs to describe the
// turn honestly.
type guardedInference struct {
	content               string
	turns                 int
	guardRetried          bool
	guardExhaustedBlocked bool
	responseRejected      bool
	finalGuardResult      guards.ApplyResult
}

// runGuardedInference runs the guard chain with full context and retry support.
// The helper owns the live guard-triggered retry path even when no guards are
// configured, so there is one authoritative inference+guard implementation.
//
// done=true means the turn ends here and err is the caller's return value —
// including the agent.ErrTurnSuspended sentinel, which must reach RunPipeline
// untouched so the turn parks rather than being "recovered" into an answer.
func (p *Pipeline) runGuardedInference(ctx context.Context, cfg Config, session *Session, policy turnpolicy.TurnEnvelopePolicy, activeGuards *guards.GuardChain, tr *trace.TraceRecorder, dr *turndiag.TurnDiagnosticsRecorder) (out guardedInference, done bool, err error) {
	guardStart := time.Now()
	liveRetryPolicy := liveGuardRetryPolicy(p.inferenceRouteIsLocal(ctx, session.SelectedToolDefs()))

	guardRun, guardErr := retryWithGuardsDetailed(ctx, p.executor, session, activeGuards, liveRetryPolicy, func() *guards.GuardContext {
		return p.buildGuardContext(session)
	}, turndiag.GuardRetryDecisionWithCostCeiling(dr),
		func() bool { return p.widenEnvelopeForToolNotSelected(ctx, session, policy, dr) })
	if guardErr != nil {
		// Yield-resume: a suspended turn must propagate the sentinel untouched. It is not a
		// terminal inference error, so it must NOT be routed through handleInitialGuardError
		// (which could "recover" a partial answer from prior tool evidence and emit it instead
		// of parking the turn). RunPipeline maps this to a parked outcome.
		if errors.Is(guardErr, agent.ErrTurnSuspended) {
			return out, true, guardErr
		}
		var initErr error
		var initDone bool
		out.content, out.turns, out.guardRetried, out.finalGuardResult, initErr, initDone = p.handleInitialGuardError(ctx, session, &guardRun, guardErr, dr)
		if initDone {
			return out, true, initErr
		}
	} else {
		out.finalGuardResult = guardRun.FinalGuardResult
		out.content = guardRun.Content
		out.turns = guardRun.Turns
		out.guardRetried = guardRun.GuardRetried
	}

	guardResult := guardRun.InitialGuardResult
	p.applyAllToolEvidenceProjections(ctx, session, activeGuards, &guardRun, &out.content, &out.finalGuardResult, dr)
	if out.guardRetried && out.finalGuardResult.RetryRequested &&
		retrypolicy.GuardExhaustionMustFailClosed(out.finalGuardResult.Violations) {
		var exhErr error
		var exhDone bool
		out.content, out.guardExhaustedBlocked, out.responseRejected, exhErr, exhDone = p.handleGuardExhaustion(ctx, session, &guardRun, out.content, out.finalGuardResult, out.guardExhaustedBlocked, dr)
		if exhDone {
			return out, true, exhErr
		}
	}
	p.recordGuardOutcomeDiagnostics(ctx, session, cfg, tr, dr, guardRun, guardResult, out.guardRetried, activeGuards, guardStart)
	return out, false, nil
}

// liveGuardRetryPolicy is the guard retry policy for a live turn.
//
// On a slow local route, NO guard re-runs: each retry re-runs the model on a
// single-slot CPU-bound host, serializing behind one slot and compounding into
// a multi-minute wedge that saturates the model and trips the breaker (F28,
// KOP-57). All-in-on-shaping makes this safe: exhaustion (here, the first
// attempt) delivers the model's content rather than a canned substitution, so
// capping re-runs to zero costs no answer, only the doomed slow re-runs.
func liveGuardRetryPolicy(routeIsLocal bool) RetryPolicy {
	policy := DefaultRetryPolicy()
	if routeIsLocal {
		policy.MaxRetries = 0
	}
	policy.ErrorOnExhaust = false
	return policy
}
