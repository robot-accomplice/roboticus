package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kopos/internal/agent"
	"kopos/internal/core"
)

// RetryPolicy controls guard-triggered re-inference behavior.
type RetryPolicy struct {
	MaxRetries     int  // Maximum retry attempts (default 2)
	InjectReason   bool // Append guard rejection reason to next prompt
	PreserveChain  bool // Carry forward rejected response as context
	ErrorOnExhaust bool // Return ErrGuardExhausted when last attempt still asks for retry
}

// DefaultRetryPolicy returns the standard retry policy.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxRetries:     2,
		InjectReason:   true,
		PreserveChain:  true,
		ErrorOnExhaust: true,
	}
}

// RetryDirective provides per-guard retry instructions (Wave 8, #73-74).
type RetryDirective struct {
	GuardName   string // Name of the guard that triggered the retry
	TokenBudget int    // Max tokens for the retry attempt (0 = use default)
	Instruction string // Specific instruction appended to the retry prompt
}

// guardRetryDirectives maps guard names to their specific retry directives.
// Only the hard-safety guards can still be looked up here. The directives for the
// deleted shaping and truthfulness guards, and for the deleted grounding judge's
// clarification_deflection verdict, were removed with them.
var guardRetryDirectives = map[string]RetryDirective{
	"literary_quote_retry": {
		GuardName:   "literary_quote_retry",
		TokenBudget: 1024,
		Instruction: "Do not narrate or quote literary passages. Provide direct factual information instead.",
	},
	"perspective": {
		GuardName:   "perspective",
		TokenBudget: 0,
		Instruction: "Do not narrate user actions in first person. Respond from your own perspective only.",
	},
	"non_repetition_v2": {
		GuardName:   "non_repetition_v2",
		TokenBudget: 0,
		Instruction: "Your previous response was too similar to an earlier message. Provide fresh, original content.",
	},
	"financial_action_truth": {
		GuardName:   "financial_action_truth",
		TokenBudget: 512,
		Instruction: "Do not claim financial actions unless a financial tool was executed and returned results.",
	},
	"action_verification": {
		GuardName:   "action_verification",
		TokenBudget: 512,
		Instruction: "Cross-reference your financial claims against actual tool execution results.",
	},
}

// GetRetryDirective returns the retry directive for a guard, or nil if none exists.
func GetRetryDirective(guardName string) *RetryDirective {
	if d, ok := guardRetryDirectives[guardName]; ok {
		return &d
	}
	return nil
}

// retryWithGuardsResume runs the guard chain starting at resumeIndex,
// skipping guards that have already been checked in a prior pass.
func retryWithGuardsResume(
	guards *GuardChain,
	content string,
	ctx *GuardContext,
	resumeIndex int,
) ApplyResult {
	result := ApplyResult{Content: content}
	for i := resumeIndex; i < len(guards.guards); i++ {
		g := guards.guards[i]
		var gr GuardResult
		if cg, ok := g.(ContextualGuard); ok && ctx != nil {
			gr = cg.CheckWithContext(result.Content, ctx)
		} else {
			gr = g.Check(result.Content)
		}
		if !gr.Passed {
			result.Violations = append(result.Violations, g.Name())
			result.ContractEvents = append(result.ContractEvents, buildGuardContractEvent(g.Name(), gr))
			if gr.Blocked || gr.Verdict == GuardBlocked {
				result.Blocked = true
				result.BlockReason = gr.Reason
				result.Content = ""
				return result
			}
			if gr.Retry {
				result.RetryRequested = true
				result.RetryReason = gr.Reason
				return result
			}
			if gr.Content != "" {
				result.Content = gr.Content
			}
		}
	}
	return result
}

// retryWithGuards runs inference through the executor and guard chain,
// retrying on guard rejection up to MaxRetries times.
func retryWithGuards(
	ctx context.Context,
	executor ToolExecutor,
	session *Session,
	guards *GuardChain,
	policy RetryPolicy,
) (string, int, error) {
	result, err := retryWithGuardsDetailed(ctx, executor, session, guards, policy, nil, nil, nil)
	if err != nil {
		return "", result.Turns, err
	}
	return result.Content, result.Turns, nil
}

// GuardRetryRun is the full guard/inference retry outcome used by the live
// pipeline path. It preserves the exact initial and final guard results so the
// caller can annotate traces and persist the applied outcome without re-running
// the guard chain out of band.
type GuardRetryRun struct {
	Content             string
	Turns               int
	GuardRetried        bool
	GuardRetryCount     int
	RetrySuppressed     bool
	RetrySuppressReason string
	InitialGuardResult  ApplyResult
	FinalGuardResult    ApplyResult
	// TurnCeilingHit marks a run that stopped at the ReAct turn ceiling. Its Content is the work
	// the loop finalized before stopping, NOT a complete answer, and callers must not treat the
	// absence of an error as proof the task finished.
	TurnCeilingHit bool
}

// buildOptionalGuardContext calls the guard-context builder when one was supplied.
func buildOptionalGuardContext(build func() *GuardContext) *GuardContext {
	if build == nil {
		return nil
	}
	return build()
}

// retryWithGuardsDetailed is the authoritative guard-triggered retry
// implementation for the live inference path.
func retryWithGuardsDetailed(
	ctx context.Context,
	executor ToolExecutor,
	session *Session,
	guards *GuardChain,
	policy RetryPolicy,
	buildGuardContext func() *GuardContext,
	decideRetry func(ApplyResult, *GuardContext) RetryDisposition,
	widenForToolNotSelected func() bool,
) (GuardRetryRun, error) {
	run := GuardRetryRun{}
	var lastReason string
	var lastViolations []string

	// Never let a forced-tool-call escalation leak past this turn's retry loop.
	defer session.SetForceToolCall(false)

	for attempt := 0; attempt <= policy.MaxRetries; attempt++ {
		if attempt > 0 {
			// Every attempt past the first is a guard-triggered re-inference: the
			// prior pass set GuardRetried at the bottom of the loop, INCLUDING the
			// grounding-judge-mediated path (a forgivable guard the judge upheld
			// rather than forgave). Count each actual retry so guard_retry_count
			// reflects reality for RCA instead of the flat 0/1 the GuardRetried
			// bool yielded (RCA turn 696abbc9: inference_attempts=6 but
			// guard_retry_count=0 because judge-mediated retries never bumped it).
			run.GuardRetryCount++
		}
		if attempt > 0 && policy.InjectReason && lastReason != "" {
			injectGuardRetryInstruction(session, lastViolations, lastReason)
		}

		content, turns, err := executor.RunLoop(ctx, session)
		run.Turns += turns
		if err != nil {
			// A turn-ceiling stop is a FRAMEWORK budget exhaustion, not a failure of the work:
			// the loop already finalized everything the run produced, and the operator either
			// declined to extend it or was not there to ask. Returning the bare error DISCARDED
			// that finalized answer and reported the stop as an `llm error`. Keep the content and
			// let it flow through the normal guard/projection path; do NOT retry, since another
			// attempt runs into the same ceiling.
			if errors.Is(err, agent.ErrMaxTurns) && strings.TrimSpace(content) != "" {
				run.TurnCeilingHit = true
				run.Content = content
				run.FinalGuardResult = applyGuardChainWithOptionalContext(guards, content, buildOptionalGuardContext(buildGuardContext))
				run.Content = run.FinalGuardResult.Content
				if run.FinalGuardResult.Blocked {
					return run, core.NewError(core.ErrPolicy, run.FinalGuardResult.BlockReason)
				}
				return run, nil
			}
			return run, err
		}

		var guardCtx *GuardContext
		if buildGuardContext != nil {
			guardCtx = buildGuardContext()
		}
		guardResult := applyGuardChainWithOptionalContext(guards, content, guardCtx)
		if attempt == 0 {
			run.InitialGuardResult = guardResult
		}
		run.FinalGuardResult = guardResult
		run.Content = guardResult.Content

		if guardResult.Blocked {
			return run, core.NewError(core.ErrPolicy, guardResult.BlockReason)
		}
		if projected, ok := projectCountOnlyResultFromToolEvidence(guardResult.Content, guardCtx); ok && !projectionIsRawToolOutput(projected, guardCtx) {
			next, err, done := applyProjectedRetryResult(guards, &run, projected, guardCtx, guardResult, attempt)
			if done {
				return run, err
			}
			guardResult = next
		}
		if projected, ok := projectWebReadResultFromToolEvidence(guardResult, guardCtx); ok && !projectionIsRawToolOutput(projected, guardCtx) {
			next, err, done := applyProjectedRetryResult(guards, &run, projected, guardCtx, guardResult, attempt)
			if done {
				return run, err
			}
			guardResult = next
		}
		if guards == nil || guards.Len() == 0 || !guardResult.RetryRequested {
			// No guard requested a retry, but the agent loop may have hard-blocked a
			// REAL registered tool the model wanted because the embedding-pruned
			// surface dropped it (tool_not_selected, general case). On a
			// light+expandable envelope that is the design's "surface insufficient"
			// signal: widen via Expanded() and retry so the next attempt's surface
			// includes the tool. The hook consumes the one-shot session signal, so a
			// subsequent pass cannot re-widen; MaxRetries still bounds total attempts.
			if attempt < policy.MaxRetries && widenForToolNotSelected != nil && widenForToolNotSelected() {
				run.GuardRetried = true
				continue
			}
			return run, nil
		}
		if decideRetry != nil {
			disposition := decideRetry(guardResult, guardCtx)
			if !disposition.Allow {
				run.RetrySuppressed = true
				run.RetrySuppressReason = disposition.Reason
				return run, nil
			}
		}

		run.GuardRetried = true
		lastReason = guardResult.RetryReason
		lastViolations = append([]string(nil), guardResult.Violations...)
		if shouldDiscardRejectedAssistantForRetry(policy, guardResult, guardCtx) {
			session.DiscardLatestAssistantMessageWithoutToolCalls()
		}
	}

	if !policy.ErrorOnExhaust {
		return run, nil
	}
	return run, fmt.Errorf("%w: after %d attempts, last reason: %s",
		core.ErrGuardExhausted, policy.MaxRetries+1, lastReason)
}

// applyProjectedRetryResult re-applies the guard chain to a deterministically
// projected response and folds the outcome into run. done=true means the retry
// loop must return (run, err): either a guard block (err != nil) or a satisfied
// projection (err == nil). done=false returns the projected guard result for
// the loop to continue evaluating. Extracted verbatim from the two projection
// blocks in retryWithGuardsDetailed (~120-line function cap).
func applyProjectedRetryResult(guards *GuardChain, run *GuardRetryRun, projected string, guardCtx *GuardContext, guardResult ApplyResult, attempt int) (ApplyResult, error, bool) {
	projectedResult := applyGuardChainWithOptionalContext(guards, projected, evidenceProjectionContext(guardCtx))
	run.Content = projectedResult.Content
	run.FinalGuardResult = projectedResult
	if attempt == 0 {
		run.InitialGuardResult = guardResult
	}
	if projectedResult.Blocked {
		return projectedResult, core.NewError(core.ErrPolicy, projectedResult.BlockReason), true
	}
	if !projectedResult.RetryRequested {
		return projectedResult, nil, true
	}
	return projectedResult, nil, false
}

// injectGuardRetryInstruction appends the guard-rejection reason and the
// guard-specific corrective instruction to the session as a system message.
// Extracted verbatim from retryWithGuardsDetailed (~120-line function cap).
func injectGuardRetryInstruction(session *Session, lastViolations []string, lastReason string) {
	prefix := "Your previous response was rejected"
	if len(lastViolations) > 0 {
		prefix = fmt.Sprintf("%s by the %s guard", prefix, strings.Join(lastViolations, ", "))
	}
	instruction := retryInstructionForViolations(lastViolations)
	session.AddSystemMessage(fmt.Sprintf("%s: %s. %s", prefix, lastReason, instruction))
}
