// Code organization: part of package llm, split from exercise_models.go (~500-line cap).

package llm

import (
	"context"
	"errors"
	"fmt"
	"kopos/internal/core"
	"kopos/internal/ledgervocab"
	"kopos/internal/modelstate"
	"strings"
	"time"
)

func newModelExerciseResult(model string) ModelExerciseResult {
	return ModelExerciseResult{
		Model:                model,
		IntentQuality:        make(map[string]float64),
		IntentAttempts:       make(map[string]int),
		IntentEfficacyCounts: make(map[string]int),
		Latencies:            make(map[string][]int64),
		PhaseLatencies:       make(map[string][]int64),
	}
}

func exerciseErrorText(message string) string {
	return core.DetectTheme().CLIError(message)
}

func modelAttributableLatencyMs(dispatch PromptDispatch) int64 {
	if dispatch.PhaseTimings != nil && dispatch.PhaseTimings.ModelInferenceMs > 0 {
		return dispatch.PhaseTimings.ModelInferenceMs
	}
	return dispatch.LatencyMs
}

func classifyExercisePass(modelLatencyMs int64, promptTimeout time.Duration) ExerciseOutcomeClass {
	if promptTimeout > 0 && modelLatencyMs > 0 {
		threshold := int64(float64(promptTimeout.Milliseconds()) * 0.80)
		if threshold > 0 && modelLatencyMs >= threshold {
			return ExerciseOutcomeSlowPass
		}
	}
	return ExerciseOutcomeCleanPass
}

func classifyExerciseFailure(err error, latencyMs int64, promptTimeout time.Duration, startState, endState *modelstate.Snapshot) ExerciseOutcomeClass {
	if err == nil {
		return ExerciseOutcomeQualityGateFailure
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ExerciseOutcomeProviderTimeout
	}
	msg := strings.ToLower(err.Error())

	// Framework-driving and precise provider failures FIRST — most specific, and
	// each must beat a broader branch that would otherwise mislabel it (grader
	// defect #6): a provider that RESPONDED is never transport_error, a 404
	// wrong-model-id is not auth (its message says "permission denied"), and
	// loop exhaustion is not a timeout (it burns the whole budget, tripping the
	// latency heuristic below).
	if strings.Contains(msg, "resource_not_found") ||
		strings.Contains(msg, "model_not_found") ||
		strings.Contains(msg, "not found the model") ||
		strings.Contains(msg, "does not exist") && strings.Contains(msg, "model") {
		return ExerciseOutcomeModelNotFound
	}
	if strings.Contains(msg, "ignored tool_choice") {
		return ExerciseOutcomeForcedToolChoiceUnsupported
	}
	if strings.Contains(msg, "empty choices") {
		return ExerciseOutcomeParseEmptyChoices
	}
	if errors.Is(err, core.ErrPolicy) {
		return ExerciseOutcomeQualityGateFailure
	}
	if strings.Contains(msg, "max turns exceeded") || strings.Contains(msg, "max turns") {
		return ExerciseOutcomeMaxTurnsExceeded
	}

	if errors.Is(err, core.ErrUnauthorized) ||
		strings.Contains(msg, "unauthorized") ||
		strings.Contains(msg, "authentication fails") ||
		strings.Contains(msg, "authentication failed") ||
		strings.Contains(msg, "invalid api key") ||
		strings.Contains(msg, "invalid_api_key") ||
		strings.Contains(msg, "permission denied") {
		return ExerciseOutcomeAuthenticationFailure
	}
	if errors.Is(err, core.ErrCreditExhausted) ||
		strings.Contains(msg, "credit exhausted") ||
		strings.Contains(msg, "credits exhausted") ||
		strings.Contains(msg, "insufficient balance") ||
		strings.Contains(msg, "insufficient_quota") ||
		strings.Contains(msg, "exceeded_current_quota") ||
		strings.Contains(msg, "exceeded quota") ||
		strings.Contains(msg, "current quota") ||
		strings.Contains(msg, "no tokens left") ||
		strings.Contains(msg, "account_suspended") {
		return ExerciseOutcomeCreditExhausted
	}
	if strings.Contains(msg, "circuit breaker open") ||
		strings.Contains(msg, "circuit breaker force-opened") {
		return ExerciseOutcomeCircuitOpen
	}
	if strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "deadline exceeded") ||
		strings.Contains(msg, "client.timeout") ||
		strings.Contains(msg, "awaiting headers") {
		return ExerciseOutcomeProviderTimeout
	}
	if promptTimeout > 0 && latencyMs > 0 && latencyMs >= promptTimeout.Milliseconds()-500 {
		return ExerciseOutcomeProviderTimeout
	}
	if strings.Contains(msg, "no providers available") ||
		strings.Contains(msg, "no provider available") ||
		strings.Contains(msg, "no eligible provider") ||
		strings.Contains(msg, "no eligible model") {
		return ExerciseOutcomeProviderSelection
	}
	if ProviderContractErrorSignature(msg) {
		return ExerciseOutcomeInvalidRequest
	}
	if providerUnreachable(startState) || providerUnreachable(endState) ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "no such host") {
		return ExerciseOutcomeProviderUnreachable
	}
	if modelUnavailable(startState) || modelUnavailable(endState) {
		return ExerciseOutcomeModelUnavailable
	}
	if runnerFailure(startState) || runnerFailure(endState) ||
		strings.Contains(msg, "runner") ||
		strings.Contains(msg, "process exited") ||
		strings.Contains(msg, "signal: killed") ||
		strings.Contains(msg, "out of memory") ||
		strings.Contains(msg, "oom") ||
		strings.Contains(msg, "panic") {
		return ExerciseOutcomeRunnerFailure
	}
	if strings.Contains(msg, "500") ||
		strings.Contains(msg, "502") ||
		strings.Contains(msg, "503") ||
		strings.Contains(msg, "504") ||
		strings.Contains(msg, "internal error") ||
		strings.Contains(msg, "server error") {
		return ExerciseOutcomeProviderServerError
	}
	return ExerciseOutcomeTransportError
}

// ProviderContractErrorSignature reports provider-boundary request-shape
// failures. These are Kopos/provider-profile contract defects, not
// availability or model-quality evidence.
func ProviderContractErrorSignature(errorText string) bool {
	msg := strings.ToLower(strings.TrimSpace(errorText))
	if msg == "" {
		return false
	}
	if strings.Contains(msg, "400") ||
		strings.Contains(msg, "422") ||
		strings.Contains(msg, "bad request") ||
		strings.Contains(msg, "invalid request") ||
		strings.Contains(msg, "invalid_request") ||
		strings.Contains(msg, "invalid_function_parameters") ||
		strings.Contains(msg, "invalid function parameters") ||
		strings.Contains(msg, "invalid template") ||
		strings.Contains(msg, "template:") ||
		strings.Contains(msg, "invalid schema") ||
		strings.Contains(msg, "schema must have type") ||
		strings.Contains(msg, "tool schema") ||
		strings.Contains(msg, "function.parameters") ||
		strings.Contains(msg, "tools[") ||
		strings.Contains(msg, "reasoning_content") ||
		strings.Contains(msg, "thinking mode must be passed back") ||
		strings.Contains(msg, "context length") ||
		strings.Contains(msg, "context window") ||
		strings.Contains(msg, "too many tokens") ||
		strings.Contains(msg, "maximum context") ||
		imageInputRejected(msg) {
		return true
	}
	return strings.Contains(msg, "oneof") ||
		strings.Contains(msg, "anyof") ||
		strings.Contains(msg, "allof")
}

// ExerciseOutcomeCountsAsEfficacyEvidence is the SINGLE source of truth for whether
// an exercise outcome class is model-quality evidence (vs an infra/framework failure
// excluded from efficacy). Exported so the rescore path (internal/modelbench) delegates
// to it instead of maintaining a second, drift-prone copy — the divergence between the
// two lists is what let framework-driving failures be counted on one path (#13).
func ExerciseOutcomeCountsAsEfficacyEvidence(class ExerciseOutcomeClass) bool {
	return exerciseOutcomeCountsAsEfficacyEvidence(class)
}

// infraFailureClassSet is ledgervocab.ExerciseInfraFailureClasses as a lookup set. DERIVED, never a
// second list: this predicate and the SQL scorecard exclusion must agree exactly, and when they
// were maintained separately they drifted by four classes -- excluded in memory while the SQL
// scorecard averaged them in as quality 0, which silently deprioritised good models in the
// router. Deriving makes drift impossible rather than merely discouraged.
var infraFailureClassSet = func() map[string]struct{} {
	s := make(map[string]struct{}, len(ledgervocab.ExerciseInfraFailureClasses))
	for _, c := range ledgervocab.ExerciseInfraFailureClasses {
		s[c] = struct{}{}
	}
	return s
}()

func exerciseOutcomeCountsAsEfficacyEvidence(class ExerciseOutcomeClass) bool {
	_, infra := infraFailureClassSet[string(class)]
	return !infra
}

func requiredToolPromptMissingExecution(prompt ExercisePrompt, timings *ExercisePhaseTimings) bool {
	return prompt.ScoringContract.ToolExpectation == ToolExpectationRequired &&
		(timings == nil || timings.ToolCallCount == 0)
}

func providerUnreachable(snapshot *modelstate.Snapshot) bool {
	if snapshot == nil || snapshot.Empty() {
		return false
	}
	return strings.EqualFold(snapshot.StateClass, "provider_unreachable")
}

func modelUnavailable(snapshot *modelstate.Snapshot) bool {
	if snapshot == nil || snapshot.Empty() {
		return false
	}
	if snapshot.ProviderReachable && !snapshot.ModelAvailable {
		return true
	}
	return strings.EqualFold(snapshot.StateClass, "model_missing") ||
		strings.EqualFold(snapshot.StateClass, "model_unavailable")
}

func runnerFailure(snapshot *modelstate.Snapshot) bool {
	if snapshot == nil || snapshot.Empty() {
		return false
	}
	return strings.EqualFold(snapshot.StateClass, "runner_failure") ||
		strings.EqualFold(snapshot.StateClass, "runner_failed")
}

// ExerciseContentIsFrameworkWithheld reports persisted exercise content that is
// a known framework-authored withheld-response template rather than model output.
//
// LEGACY ROWS ONLY. Its sole caller is NormalizeExerciseResultClass, which runs when a persisted
// row carries no result_class at all -- rows written before the class was recorded, alongside
// classifyLegacyExerciseError and legacyBlankZeroFailure. It must NOT be used on the live path:
// framework-authored answers now carry Outcome.ResponseRejected and ContentOrigin, so reconstructing
// that fact by matching English is both the banned reconstruction and worse than the flag.
//
// It is retained rather than deleted because it is the only thing that can classify a historical
// row, and it is deliberately frozen: the phrasings below are the ones those OLD rows contain.
// Neither is emitted by the product today, so adding a new phrasing here would be reconstructing a
// fact the flag already carries -- a live-path matcher wearing a legacy label.
func ExerciseContentIsFrameworkWithheld(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "held this back rather than send it") ||
		strings.Contains(lower, "repeatedly failed a required accuracy or safety check")
}

func filterExerciseMatrix(intent IntentClass) []ExercisePrompt {
	filtered := make([]ExercisePrompt, 0, len(ExerciseMatrix))
	for _, prompt := range ExerciseMatrix {
		if prompt.Intent == intent {
			filtered = append(filtered, prompt)
		}
	}
	return filtered
}

func filterExerciseMatrixRow(prompts []ExercisePrompt, selector string) ([]ExercisePrompt, error) {
	intent, complexity, err := ParseExerciseRowSelector(selector)
	if err != nil {
		return nil, err
	}
	for _, prompt := range prompts {
		if prompt.Intent == intent && prompt.Complexity == complexity {
			return []ExercisePrompt{prompt}, nil
		}
	}
	return nil, fmt.Errorf("ExerciseModels: no prompt matched row selector %s", strings.ToUpper(strings.TrimSpace(selector)))
}

func filterExerciseMatrixRows(prompts []ExercisePrompt, selectors []string) ([]ExercisePrompt, error) {
	wanted := make(map[string]struct{}, len(selectors))
	for _, selector := range selectors {
		intent, complexity, err := ParseExerciseRowSelector(selector)
		if err != nil {
			return nil, err
		}
		wanted[exerciseRowSelector(intent, complexity)] = struct{}{}
	}
	filtered := make([]ExercisePrompt, 0, len(wanted))
	for _, prompt := range prompts {
		if _, ok := wanted[exerciseRowSelector(prompt.Intent, prompt.Complexity)]; ok {
			filtered = append(filtered, prompt)
		}
	}
	if len(filtered) == 0 {
		return nil, fmt.Errorf("ExerciseModels: no prompts matched row selectors %s", strings.Join(selectors, ", "))
	}
	return filtered, nil
}

func exerciseRowSelector(intent IntentClass, complexity ComplexityLevel) string {
	return fmt.Sprintf("%s:C%d", intent.String(), complexity)
}

func appendPhaseLatencies(target map[string][]int64, timings *ExercisePhaseTimings) {
	if target == nil || timings == nil {
		return
	}
	target["MODEL_INFERENCE"] = append(target["MODEL_INFERENCE"], timings.ModelInferenceMs)
	target["TOOL_EXECUTION"] = append(target["TOOL_EXECUTION"], timings.ToolExecutionMs)
	target["FRAMEWORK_OVERHEAD"] = append(target["FRAMEWORK_OVERHEAD"], timings.FrameworkOverheadMs)
	if timings.TotalMs > 0 {
		target["TOTAL_PIPELINE"] = append(target["TOTAL_PIPELINE"], timings.TotalMs)
	}
}

// imageInputRejected reports a provider refusing an image part it cannot read. llama-server
// without --mmproj answers this with a 500, so the status code alone does not show it.
func imageInputRejected(errorText string) bool {
	return strings.Contains(strings.ToLower(errorText), "image input is not supported")
}
