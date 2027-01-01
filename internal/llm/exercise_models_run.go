// Code organization: part of package llm, split from exercise_models.go (~500-line cap).

package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	hostsampler "roboticus/internal/hostresources/sampler"
	"roboticus/internal/modelstate"
	"strings"
	"time"
)

// ExerciseModels runs the full exercise flow for each requested model:
// warm-up → iterations × scored matrix → per-intent aggregation. The
// returned report is self-contained; callers render it without any
// further orchestrator calls.
//
// Error semantics: the orchestrator itself does not fail on individual
// prompt or model errors — those are captured on the per-model result
// (Fail counter, per-prompt Err via OnPrompt). A non-nil returned
// error indicates a usage mistake (empty Models list, nil SendPrompt,
// nil IsLocal, nil ModelTimeout) OR ctx cancellation. Transport and
// quality problems are DATA, not errors.
// validateExerciseRequest validates required ExerciseRequest fields, normalizes
// defaults (warm-up mode, iterations, progress writer) in place, and resolves
// the prompt set from intent/row filters. Returns an error for usage mistakes.
// Behavior-preserving extraction from ExerciseModels.
func validateExerciseRequest(req *ExerciseRequest) ([]ExercisePrompt, error) {
	// Validate required fields up front rather than allowing nil-deref
	// deep in the loop.
	if len(req.Models) == 0 {
		return nil, errors.New("ExerciseModels: Models list is empty")
	}
	if req.SendPrompt == nil {
		return nil, errors.New("ExerciseModels: SendPrompt is required")
	}
	if req.SendWarmup == nil {
		return nil, errors.New("ExerciseModels: SendWarmup is required")
	}
	if req.IsLocal == nil {
		return nil, errors.New("ExerciseModels: IsLocal is required")
	}
	if req.ModelTimeout == nil {
		return nil, errors.New("ExerciseModels: ModelTimeout is required")
	}
	if req.IntentFilter != nil && !IsValidIntentClass(*req.IntentFilter) {
		return nil, fmt.Errorf("ExerciseModels: invalid IntentFilter %d", *req.IntentFilter)
	}
	if req.WarmupMode == "" {
		req.WarmupMode = ExerciseWarmupAuto
	}
	if req.WarmupMode != ExerciseWarmupAuto && req.WarmupMode != ExerciseWarmupSkip && req.WarmupMode != ExerciseWarmupForce {
		return nil, fmt.Errorf("ExerciseModels: invalid WarmupMode %q", req.WarmupMode)
	}
	if req.Iterations < 1 {
		req.Iterations = 1
	}
	// Normalize nil progress writer to io.Discard so downstream
	// helpers (RunWarmupStage, RunWithSpinner) can always write
	// unconditionally without nil guards. Tests that don't care
	// about progress output rely on this normalization.
	if req.Progress == nil {
		req.Progress = io.Discard
	}
	prompts := ExerciseMatrix
	if req.IntentFilter != nil {
		prompts = filterExerciseMatrix(*req.IntentFilter)
	}
	if strings.TrimSpace(req.PromptFilter) != "" {
		filtered, err := filterExerciseMatrixRow(prompts, req.PromptFilter)
		if err != nil {
			return nil, err
		}
		prompts = filtered
	} else if len(req.PromptFilters) > 0 {
		filtered, err := filterExerciseMatrixRows(prompts, req.PromptFilters)
		if err != nil {
			return nil, err
		}
		prompts = filtered
	}
	if len(prompts) == 0 {
		return nil, errors.New("ExerciseModels: no prompts matched the requested filter")
	}
	return prompts, nil
}

// exerciseAccumulator gathers per-model quality aggregation across scored
// prompt rows. Quality averages use scorecard denominator semantics: every
// evaluable scored row counts, including quality-gate failures.
type exerciseAccumulator struct {
	intentSums   map[string]float64
	intentCounts map[string]int
	qualitySum   float64
	qualityCount int
}

func newExerciseAccumulator() exerciseAccumulator {
	return exerciseAccumulator{
		intentSums:   make(map[string]float64),
		intentCounts: make(map[string]int),
	}
}

// finalize writes the accumulated quality averages onto the model result.
func (a *exerciseAccumulator) finalize(mr *ModelExerciseResult) {
	if a.qualityCount > 0 {
		mr.AvgQuality = a.qualitySum / float64(a.qualityCount)
	}
	for intent, sum := range a.intentSums {
		if a.intentCounts[intent] > 0 {
			mr.IntentQuality[intent] = sum / float64(a.intentCounts[intent])
		}
	}
}

// runExercisePrompt dispatches a single exercise prompt under a spinner, scores
// the response (applying the required-tool quality cap), records the outcome
// classification and pass/fail counters on mr, and folds efficacy-bearing rows
// into the accumulator. Behavior-preserving extraction from ExerciseModels.
func runExercisePrompt(ctx context.Context, req ExerciseRequest, model string, modelTimeout time.Duration, ep ExercisePrompt, promptNum, totalPrompts, iter int, mr *ModelExerciseResult, acc *exerciseAccumulator) PromptOutcome {
	// The result row (including its "[N/M] MODEL INTENT:Cx" label) is rendered by
	// the OnPrompt callback AFTER the dispatch returns, in one atomic write under
	// the orchestrator's output mutex. We deliberately do NOT print a prefix or run
	// an animated per-prompt spinner here: this function is invoked from a local
	// lane and N cloud lanes CONCURRENTLY (see ExerciseModels callers), and a
	// per-goroutine spinner writing to the shared progress stream interleaves the
	// lanes' prefixes/spinners and lets one lane's result close another's prefix
	// line — cross-wiring the row label and the response. Streaming complete rows
	// as each prompt finishes keeps the operator informed without that hazard.
	var (
		dispatch        PromptDispatch
		err             error
		modelStateStart *modelstate.Snapshot
		modelStateEnd   *modelstate.Snapshot
	)
	if req.SampleModelState != nil {
		modelStateStart = req.SampleModelState(ctx, model)
	}
	resourceStart := hostsampler.Sample(ctx)
	start := time.Now()
	promptTimeout := ExercisePromptTimeout(modelTimeout, ep)
	dispatch, err = req.SendPrompt(ctx, model, ModelFacingPrompt(ep), promptTimeout)
	resourceEnd := hostsampler.Sample(ctx)
	if req.SampleModelState != nil {
		modelStateEnd = req.SampleModelState(ctx, model)
	}
	// SendPrompt is allowed to return latencyMs==0 if it
	// doesn't track its own timing; fall back to our
	// start-based measurement so callers always see a
	// reasonable number.
	if dispatch.LatencyMs == 0 {
		dispatch.LatencyMs = time.Since(start).Milliseconds()
	}
	modelLatencyMs := modelAttributableLatencyMs(dispatch)

	intent := ep.Intent.String()
	mr.IntentAttempts[intent]++
	outcome := PromptOutcome{
		PromptIndex:        promptNum,
		TotalPrompts:       totalPrompts,
		Prompt:             ep,
		Model:              model,
		Iteration:          iter,
		TotalIterations:    req.Iterations,
		LatencyMs:          dispatch.LatencyMs,
		ModelLatencyMs:     modelLatencyMs,
		DecodeTokensPerSec: reportedDecodeTokensPerSec(dispatch),
		PrefillMs:          reportedPrefillMs(dispatch),
		PromptTimeoutMs:    promptTimeout.Milliseconds(),
		TurnID:             dispatch.TurnID,
		PhaseTimings:       dispatch.PhaseTimings,
		ResourceStart:      &resourceStart,
		ResourceEnd:        &resourceEnd,
		ModelStateStart:    modelStateStart,
		ModelStateEnd:      modelStateEnd,
		// Carried here rather than in the scored branch below: a row that timed out or errored
		// can still have a failed tool behind it, and that is exactly the row where knowing
		// whether the framework caused the outcome matters most.
		ToolFaults: dispatch.ToolFaults,
	}
	// Attributed once, here, so every branch below reports the same thing: a row whose tool calls
	// the FRAMEWORK refused is not a measurement of the model, whatever it scored.
	outcome.FrameworkFault = FrameworkFaultReason(dispatch.ToolFaults)

	switch {
	case err != nil:
		mr.Fail++
		outcome.Err = err
		outcome.OutcomeClass = classifyExerciseFailure(err, dispatch.LatencyMs, promptTimeout, outcome.ModelStateStart, outcome.ModelStateEnd)
	// ResponseRejected alone: it now covers every framework-authored answer, including the loop's
	// honest-limitation fallbacks, which is what the prose matcher here was standing in for. That
	// matcher reconstructed a fact the framework already knew by grepping English, and it had rotted
	// besides -- the two phrasings it looked for are emitted nowhere in the product.
	case dispatch.ResponseRejected:
		mr.Fail++
		outcome.Content = dispatch.ResponseText
		outcome.OutcomeClass = ExerciseOutcomeResponseRejected
	case dispatch.ResponseText == "":
		mr.Fail++
		outcome.OutcomeClass = ExerciseOutcomeEmptyResponse
		// Distinct failure mode from transport error —
		// caller can differentiate via outcome.Err==nil
		// && !outcome.Passed.
	default:
		quality, artifactEvidence, gradingReasons := ScoreExerciseResponseWithReasons(ep, dispatch.ResponseText, ResponseEvidence{WrittenArtifact: dispatch.WrittenArtifact, ToolSucceeded: dispatch.ToolSucceeded, SucceededTools: dispatch.SucceededTools, RecallMemoryAllEmpty: dispatch.RecallMemoryAllEmpty, ToolOutput: dispatch.ToolOutput, ToolAttempted: dispatch.ToolAttempted, LedgerFault: dispatch.LedgerFault, LedgerConsulted: dispatch.LedgerConsulted, FrameworkFault: outcome.FrameworkFault})
		if requiredToolPromptMissingExecution(ep, dispatch.PhaseTimings) {
			quality = minFloat(quality, 0.49)
		}
		outcome.Content = dispatch.ResponseText
		outcome.Quality = quality
		outcome.ArtifactEvidence = artifactEvidence
		outcome.GradingReasons = gradingReasons
		outcome.LedgerFault = dispatch.LedgerFault
		outcome.Passed = ExerciseRowPassed(quality, artifactEvidence)
		if outcome.Passed {
			mr.Pass++
			outcome.OutcomeClass = classifyExercisePass(modelLatencyMs, promptTimeout)
		} else {
			mr.Fail++
			outcome.OutcomeClass = ExerciseOutcomeQualityGateFailure
		}
	}

	if exerciseOutcomeCountsAsEfficacyEvidence(outcome.OutcomeClass) {
		mr.Latencies[intent] = append(mr.Latencies[intent], modelLatencyMs)
		appendPhaseLatencies(mr.PhaseLatencies, dispatch.PhaseTimings)
		acc.qualityCount++
		acc.intentCounts[intent]++
		mr.IntentEfficacyCounts[intent]++
		acc.qualitySum += outcome.Quality
		acc.intentSums[intent] += outcome.Quality
	}
	return outcome
}

// runModelWarmup runs the per-model warm-up stage before the scored matrix,
// honoring the warm-up mode. It returns the (possibly forced) warmLocal flag and
// whether the model is unreachable — in which case mr is marked skipped and the
// caller drops the model. Behavior-preserving extraction from ExerciseModels.
func runModelWarmup(ctx context.Context, req ExerciseRequest, model string, modelTimeout time.Duration, warmLocal bool, mr *ModelExerciseResult) (bool, bool) {
	// Warm-up BEFORE the scored matrix. Fires once per model;
	// all iterations share the warmed model. See warmup_stage.go
	// for the per-phase rationale.
	if req.WarmupMode == ExerciseWarmupSkip {
		mr.Warmup = WarmupStageResult{Skipped: true}
		_, _ = fmt.Fprintln(req.Progress, "    Warm-up: skipped (--warmup skip)")
		_, _ = fmt.Fprintln(req.Progress)
	} else {
		if req.WarmupMode == ExerciseWarmupForce {
			warmLocal = true
		}
		mr.Warmup = RunWarmupStage(ctx, req.Progress, model, warmLocal, modelTimeout, req.SendWarmup)
	}
	if warmLocal && mr.Warmup.FailedBothCalls() {
		mr.Skipped = true
		mr.SkipReason = "model unreachable"
		_, _ = fmt.Fprintf(req.Progress, "    %s\n\n", exerciseErrorText("model unreachable"))
		return warmLocal, true
	}
	return warmLocal, false
}

func ExerciseModels(ctx context.Context, req ExerciseRequest) (ExerciseReport, error) {
	prompts, err := validateExerciseRequest(&req)
	if err != nil {
		return ExerciseReport{}, err
	}

	report := ExerciseReport{}
	faultAlreadyRaised := false
	unreachableLocalProviders := req.UnreachableLocalProviders
	if unreachableLocalProviders == nil {
		unreachableLocalProviders = make(map[string]struct{})
	}

	for _, model := range req.Models {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		mr, runErr := exerciseSingleModel(ctx, req, model, prompts, unreachableLocalProviders, &faultAlreadyRaised)
		report.Models = append(report.Models, mr)
		if runErr != nil {
			return report, runErr
		}
	}
	return report, nil
}

func exerciseSingleModel(ctx context.Context, req ExerciseRequest, model string, prompts []ExercisePrompt, unreachableLocalProviders map[string]struct{}, faultAlreadyRaised *bool) (ModelExerciseResult, error) {
	warmLocal := req.IsLocal(model)
	localProvider := exerciseModelProvider(model)
	if warmLocal {
		if _, blocked := unreachableLocalProviders[localProvider]; blocked {
			return skipUnreachableLocalModel(req, model, localProvider), nil
		}
	}

	_, _ = fmt.Fprintf(req.Progress, "\n  ▶ Exercising %s\n\n", model)
	modelTimeout := req.ModelTimeout(model)
	mr := newModelExerciseResult(model)

	var unreachable bool
	warmLocal, unreachable = runModelWarmup(ctx, req, model, modelTimeout, warmLocal, &mr)
	if unreachable {
		unreachableLocalProviders[localProvider] = struct{}{}
		return mr, nil
	}

	totalPrompts := len(prompts) * req.Iterations
	if req.OnPromptHeader != nil {
		req.OnPromptHeader(totalPrompts)
	}
	acc := newExerciseAccumulator()
	err := runExerciseIterations(ctx, req, model, modelTimeout, prompts, totalPrompts, warmLocal, localProvider, unreachableLocalProviders, faultAlreadyRaised, &mr, &acc)
	acc.finalize(&mr)
	return mr, err
}

func skipUnreachableLocalModel(req ExerciseRequest, model, localProvider string) ModelExerciseResult {
	mr := newModelExerciseResult(model)
	mr.Skipped = true
	mr.SkipReason = "model unreachable"
	_, _ = fmt.Fprintf(
		req.Progress,
		"\n  %s %s: local provider %s already reported model unreachable; investigate the local model framework before exercising more %s models.\n\n",
		exerciseErrorText("model unreachable"),
		model,
		localProvider,
		localProvider,
	)
	return mr
}

func runExerciseIterations(
	ctx context.Context,
	req ExerciseRequest,
	model string,
	modelTimeout time.Duration,
	prompts []ExercisePrompt,
	totalPrompts int,
	warmLocal bool,
	localProvider string,
	unreachableLocalProviders map[string]struct{},
	faultAlreadyRaised *bool,
	mr *ModelExerciseResult,
	acc *exerciseAccumulator,
) error {
	consecutiveUnreachable := 0
	consecutiveSlow := 0
	for iter := 1; iter <= req.Iterations; iter++ {
		for i, ep := range prompts {
			if err := ctx.Err(); err != nil {
				return err
			}
			promptNum := (iter-1)*len(prompts) + i + 1
			outcome := runExercisePrompt(ctx, req, model, modelTimeout, ep, promptNum, totalPrompts, iter, mr, acc)
			if req.OnPrompt != nil {
				req.OnPrompt(outcome)
			}
			if !*faultAlreadyRaised && outcome.FrameworkFault != "" {
				*faultAlreadyRaised = true
				if !authorizeFaultedBenchmarkRun(ctx, req, model, outcome.FrameworkFault) {
					return ErrBenchmarkAbandoned
				}
			}
			if stop := checkLocalExerciseStop(req, warmLocal, localProvider, outcome.OutcomeClass, &consecutiveUnreachable, &consecutiveSlow, unreachableLocalProviders, mr); stop {
				return nil
			}
			if outcome.OutcomeClass == ExerciseOutcomeProviderUnreachable && (warmLocal || localProvider != "") {
				waitForLocalSidecarRecovery(ctx, req, model)
			}
		}
	}
	return nil
}

var (
	localSidecarRecoveryTimeout = 30 * time.Second
	localSidecarRecoveryPoll    = 1 * time.Second
)

// waitForLocalSidecarRecovery polls ProbeModelState after a local sidecar
// provider_unreachable failure so a transient sidecar crash/restart finishes
// before the next benchmark row is dispatched (#425).
func waitForLocalSidecarRecovery(ctx context.Context, req ExerciseRequest, model string) {
	if req.SampleModelState == nil {
		return
	}
	deadline := time.Now().Add(localSidecarRecoveryTimeout)
	for {
		snap := req.SampleModelState(ctx, model)
		if snap == nil || !strings.EqualFold(snap.StateClass, "provider_unreachable") {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(localSidecarRecoveryPoll):
		}
	}
}

func checkLocalExerciseStop(
	req ExerciseRequest,
	warmLocal bool,
	localProvider string,
	outcomeClass ExerciseOutcomeClass,
	consecutiveUnreachable *int,
	consecutiveSlow *int,
	unreachableLocalProviders map[string]struct{},
	mr *ModelExerciseResult,
) bool {
	if !warmLocal {
		return false
	}
	if ExerciseOutcomeIndicatesModelUnreachable(outcomeClass) {
		*consecutiveUnreachable++
	} else {
		*consecutiveUnreachable = 0
	}
	if *consecutiveUnreachable >= 2 {
		mr.Skipped = true
		mr.SkipReason = "model unreachable"
		unreachableLocalProviders[localProvider] = struct{}{}
		_, _ = fmt.Fprintf(req.Progress, "    %s\n\n", exerciseErrorText("model unreachable"))
		return true
	}
	if outcomeClass == ExerciseOutcomeProviderTimeout {
		*consecutiveSlow++
	} else {
		*consecutiveSlow = 0
	}
	if backoff, reason := exerciseRunShouldBackOff(outcomeClass, *consecutiveSlow); backoff {
		mr.Skipped = true
		mr.SkipReason = reason
		_, _ = fmt.Fprintf(req.Progress, "    %s\n\n", exerciseErrorText(reason))
		return true
	}
	return false
}
