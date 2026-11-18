// Code organization: part of package llm, split from service_complete.go (~500-line cap).

package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kopos/internal/core"
	"kopos/internal/hostresources"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// localKVTimings extracts a llama.cpp server's per-request KV-cache stats from the raw
// response — cache_n (prompt tokens REUSED from the slot's KV cache), prompt_n (tokens
// RE-EVALUATED), and prompt_ms (prompt-eval wall time). Present only for the bundled
// local host; cloud responses have no `timings` object (ok=false). Surfacing these makes
// KV reuse queryable per attempt (the harness for diagnosing single-slot prefix-cache
// eviction on the local chat host) instead of buried in the raw provider_response_json.
func localKVTimings(rawResponse []byte) (cacheN, promptN int, promptMs float64, ok bool) {
	if len(rawResponse) == 0 {
		return 0, 0, 0, false
	}
	var envelope struct {
		Timings *struct {
			CacheN   int     `json:"cache_n"`
			PromptN  int     `json:"prompt_n"`
			PromptMs float64 `json:"prompt_ms"`
		} `json:"timings"`
	}
	if err := json.Unmarshal(rawResponse, &envelope); err != nil || envelope.Timings == nil {
		return 0, 0, 0, false
	}
	return envelope.Timings.CacheN, envelope.Timings.PromptN, envelope.Timings.PromptMs, true
}

// finalizeSuccessfulAttempt tags the response with provider metadata, applies
// response transforms, records quality/latency/cost observations, and emits the
// observer success event for a completed inference attempt. Behavior-preserving
// extraction from completeWithFallback's success path.
func (s *Service) finalizeSuccessfulAttempt(ctx context.Context, req *Request, resp *Response, pm providerModel, client *Client, latencyMs int64, obs InferenceObserver, start time.Time, parentEventID string, rawResponse []byte) {
	// Tag response with provider metadata so the pipeline can make
	// routing decisions (confidence evaluation, escalation) at its layer.
	resp.Provider = pm.provider
	resp.IsLocal = client.provider.IsLocal
	resp.LatencyMs = latencyMs

	// Apply response transforms (strip <think> blocks, injection markers, etc.).
	if s.transforms != nil {
		resp.Content = s.transforms.Apply(resp.Content)
	}

	// Record quality and latency observations for model routing feedback.
	qScore := qualityFromResponse(resp)
	if s.quality != nil {
		s.quality.Record(resp.Model, qScore)
	}
	// Also record with intent context for per-(model, intent) quality cells.
	if s.intentQuality != nil && req.IntentClass != "" {
		s.intentQuality.RecordWithIntent(resp.Model, req.IntentClass, qScore)
	}
	if s.latency != nil {
		s.latency.Record(resp.Model, latencyMs)
	}

	// Record cost asynchronously via tracked worker pool.
	// Pass quality score and latency through CostMetadata so they're
	// persisted to inference_costs (previously always empty).
	pName := pm.provider
	costMeta := CostMetadata{
		Latency: latencyMs,
		Quality: qScore,
	}
	s.bgWorker.Submit("recordCost", func(ctx context.Context) {
		s.recordCostWithMeta(ctx, pName, resp, costMeta)
	})

	log.Debug().Str("provider", pm.provider).Str("model", resp.Model).Int("tokens_in", resp.Usage.InputTokens).Int("tokens_out", resp.Usage.OutputTokens).Int64("latency_ms", latencyMs).Msg("inference completed")
	if obs != nil {
		attemptEndResources := hostresources.Sample(ctx)
		details := map[string]any{
			"provider":       pm.provider,
			"model":          resp.Model,
			"tokens_in":      resp.Usage.InputTokens,
			"tokens_out":     resp.Usage.OutputTokens,
			"latency_ms":     latencyMs,
			"is_local":       resp.IsLocal,
			"host_resources": attemptEndResources,
		}
		// Surface local KV-cache reuse (cache_n reused / prompt_n re-evaluated) as first-
		// class fields so single-slot prefix-cache diagnosis is queryable per attempt.
		if cacheN, promptN, promptMs, ok := localKVTimings(rawResponse); ok {
			details["kv_cache_n"] = cacheN
			details["kv_prompt_n"] = promptN
			details["kv_prompt_ms"] = promptMs
		}
		addTraceEnvelope(details, "provider_response", rawResponse)
		obs.RecordTimedEvent("model_attempt_finished", "ok",
			"inference attempt succeeded",
			"One model candidate completed successfully.",
			start, parentEventID, details,
		)
		obs.SetSummaryField("resource_snapshot", attemptEndResources)
		obs.SetSummaryField("final_model", resp.Model)
		obs.SetSummaryField("final_provider", pm.provider)
	}
}

// recordFailedAttempt records circuit-breaker outcome and the observer failure
// event for an inference attempt that returned an error, distinguishing
// permanent credit exhaustion from transient/auth failures. Behavior-preserving
// extraction from completeWithFallback's error path; the caller still owns
// lastErr assignment and the loop continue.
// breakerAction is how a failed inference attempt should affect the provider's
// circuit breaker.
type breakerAction int

const (
	breakerRecordFailure      breakerAction = iota // counts against provider health (transient/auth/5xx/network)
	breakerRecordCreditError                       // permanent trip — 402: the account genuinely can't pay
	breakerSkipFrameworkError                      // our malformed request; the provider is healthy
	breakerSkipLoadTimeout                         // a slow LOCAL model load/deadline timeout — busy, not down
)

// isDeadlineTimeoutError reports whether err is a deadline/timeout-class failure
// (context deadline exceeded, client timeout, awaiting headers) — the signature
// of a slow or still-loading model rather than a down provider. Reuses the
// observer's error classifier so the timeout vocabulary lives in one place.
func isDeadlineTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	reason, _ := classifyInferenceError(err)
	return reason == "provider_timeout"
}

// breakerActionForError decides whether a failed attempt counts against the
// provider's circuit breaker. A framework contract violation — an invalid_request
// the framework itself built (tool_calls pairing, tool schema, tool_choice, a
// tool-use turn routed to a non-tool model, oversized context) — must NOT trip the
// breaker: the provider is healthy and correctly rejected OUR request. Penalizing
// it sidelines a healthy, funded provider and cascades the identical guaranteed-400
// request down the fallback chain (RCA: a continuity answer was lost to a moonshot
// 400 after deepseek's breaker tripped on framework-authored 400s). Such errors
// must be surfaced loud as framework bugs, not counted as provider unhealth.
func breakerActionForError(err error) breakerAction {
	if err == nil {
		return breakerRecordFailure
	}
	switch {
	case errors.Is(err, core.ErrCreditExhausted):
		return breakerRecordCreditError
	case ProviderContractErrorSignature(err.Error()):
		return breakerSkipFrameworkError
	default:
		return breakerRecordFailure
	}
}

// inferenceTimeoutStage labels WHERE a deadline timeout fired so the failure is
// self-diagnosable (Rule 14): no response bytes means the model never produced a
// first token (TTFT stall — still computing / loading), whereas partial bytes mean
// it stalled mid-response. Without this the timeout event carried only the bare
// reason_code "provider_timeout".
func inferenceTimeoutStage(rawResponse []byte) string {
	if len(rawResponse) > 0 {
		return "mid_response"
	}
	return "awaiting_response"
}

func recordFailedAttempt(ctx context.Context, req *Request, err error, pm providerModel, cb *CircuitBreaker, trackBreaker, isLocal, hasFallbackRemaining bool, obs InferenceObserver, start time.Time, parentEventID string, rawResponse, requestBody []byte) {
	attemptEndResources := hostresources.Sample(ctx)
	// Distinguish permanent errors from transient failures.
	// Credit exhaustion permanently trips the breaker — 402 means
	// the account genuinely can't pay.
	// Auth errors (401) use normal failure recording — API keys can
	// be added or rotated, so these should auto-recover via cooldown.
	if trackBreaker {
		action := breakerActionForError(err)
		// A slow LOCAL model that exceeds the inference deadline is loading or
		// busy, not a down provider. Counting it trips the breaker on the sole
		// local route (no fallback) into a total outage that never self-recovers
		// (RCA: bundled-chat breaker stuck open during the 14B's ~75s cold load
		// while /health was 200 throughout). Observe it; do not penalize health.
		if isLocal && action == breakerRecordFailure && isDeadlineTimeoutError(err) {
			action = breakerSkipLoadTimeout
		}
		switch action {
		case breakerRecordCreditError:
			cb.RecordCreditError()
			log.Error().Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("provider credit exhausted: circuit breaker tripped permanently")
		case breakerSkipFrameworkError:
			// WE built a malformed request; the provider correctly rejected it. Do
			// not penalize a healthy provider's breaker (that sidelines a funded
			// provider and cascades the same guaranteed-400 down the chain). Fail
			// loud as a framework bug instead.
			// Record WHAT we built, not just that it was wrong: see logFrameworkContractError.
			logFrameworkContractError(err, pm.provider, pm.model, req.Messages)
		case breakerSkipLoadTimeout:
			// Slow/loading local model: failing this attempt is honest, but tripping
			// the breaker would block the sole local route. The route self-recovers
			// once the model finishes loading (and OnHealthy clears any stale trip).
			log.Warn().Err(err).Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("local model load/deadline timeout: slow, not unhealthy; breaker NOT tripped (route self-recovers when it finishes loading)")
		default:
			// Transient/auth/5xx/network: count against provider health. Auth (401)
			// auto-recovers via cooldown; its cause is recorded by the observer's
			// classifyInferenceError (provider_authentication_failure), so no special
			// branch is needed here just to log the same RecordFailure outcome.
			cb.RecordFailure()
		}
	}
	if req.NoEscalate {
		log.Warn().Err(err).Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("measured provider failed")
	} else {
		log.Warn().Err(err).Str("llm", pm.provider+"/"+pm.model).Str("provider", pm.provider).Str("model", pm.model).Msg("provider failed, trying next")
	}
	if obs != nil {
		reasonCode, pressure := classifyInferenceError(err)
		details := map[string]any{
			"provider":       pm.provider,
			"model":          pm.model,
			"error":          err.Error(),
			"reason_code":    reasonCode,
			"host_resources": attemptEndResources,
		}
		// Deadline-timeout self-diagnosis (Rule 14): record WHERE the time went and
		// how long elapsed, so a "provider_timeout" is diagnosable from this one
		// event instead of "no stage detail recorded".
		if isDeadlineTimeoutError(err) {
			details["timeout_stage"] = inferenceTimeoutStage(rawResponse)
			details["elapsed_ms"] = time.Since(start).Milliseconds()
		}
		addTraceEnvelope(details, "provider_response", rawResponse)
		// Attach the EXACT request bytes that failed so the failure record is
		// self-contained for RCA (Rule 14): a framework-built invalid request
		// (orphaned tool_calls, an un-normalized tool schema, an incompatible
		// tool_choice) is provable from this one event without joining back to the
		// model_attempt_started event — which, after a no-tools retry, holds the
		// original request rather than the re-prepared one that actually failed.
		addTraceEnvelope(details, "provider_request", requestBody)
		eventDescription := "One model attempt failed, so the system will try another option."
		if req.NoEscalate {
			eventDescription = "The directly measured model failed; fallback is disabled for this request."
		} else if hasFallbackRemaining {
			obs.IncrementSummaryCounter("fallback_count", 1)
		} else {
			eventDescription = "The model attempt failed and no fallback route remained."
		}
		// The time a FAILED attempt spent is still model time, and it is recorded under the same
		// key the success path uses. The failure path set only `elapsed_ms` (and only
		// conditionally), while the aggregator reads `latency_ms` -- one fact under two names, so a
		// failed attempt contributed ZERO to TotalInferenceMs. The consequence is not cosmetic: the
		// model's own failed time is then billed to the FRAMEWORK, because framework latency is
		// derived as total minus inference. Measured in the 2026-08-08 baseline-primary soak: a
		// 157.7s attempt that ended in a provider 400 was attributed to the framework, making that
		// turn read as 60.3% framework-bound when the framework spent ~1s of it. 173s across the
		// run. Same class as e6753b01, which fixed it for calls killed in flight.
		details["latency_ms"] = time.Since(start).Milliseconds()
		obs.RecordTimedEvent("model_attempt_finished", "error",
			"inference attempt failed",
			eventDescription,
			start, parentEventID, details,
		)
		obs.SetSummaryField("resource_pressure", pressure)
		obs.SetSummaryField("resource_snapshot", attemptEndResources)
		obs.SetSummaryField("primary_diagnosis", inferPrimaryDiagnosis(reasonCode))
		obs.SetSummaryField("diagnosis_confidence", 0.72)
		if !req.NoEscalate {
			obs.RecordEvent("fallback_triggered", "error",
				"fallback triggered after provider/model failure",
				"The system switched to another model because the previous one failed.",
				map[string]any{
					"provider":    pm.provider,
					"model":       pm.model,
					"reason_code": reasonCode,
					"llm_caller":  callerTag(ctx),
				},
			)
		}
	}
}

// breakerSkipError returns a non-nil error (and records the observer fallback
// event) when the provider's circuit breaker is open, so the caller can skip the
// candidate and try the next one. Returns nil when the breaker permits the call.
//
// soleLocalRoute is true when this is the only candidate in the chain AND it is a
// local provider. A circuit breaker exists to fail OVER to an alternative; a sole
// local route has none. recordFailedAttempt already exempts local load/deadline
// timeouts from tripping the breaker, but other non-health-signal errors (e.g. a
// caller cancellation) can still open it — and on a sole local route any open state
// has no failover to offer, so blocking just converts a transient/slow local into a
// total outage. So an ordinary open state must not BLOCK the only model. Credit
// exhaustion (402) and the operator force-open kill-switch are explicit decisions
// and still block.
func breakerSkipError(ctx context.Context, cb *CircuitBreaker, pm providerModel, soleLocalRoute bool) error {
	if cb.Allow() {
		return nil
	}
	if soleLocalRoute && !cb.IsCreditTripped() && !cb.IsForcedOpen() {
		if obs := inferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("breaker_bypassed_sole_local", "warning",
				"circuit breaker bypassed: sole local provider has no fallback",
				"The only available model's circuit breaker was open after recent slow or failed turns, but since there is no other model to fall back to, the system tried it anyway instead of refusing outright.",
				map[string]any{"provider": pm.provider, "model": pm.model},
			)
		}
		return nil
	}
	reasonCode := "provider_circuit_open"
	var lastErr error
	if cb.IsCreditTripped() {
		lastErr = core.NewError(core.ErrCreditExhausted, fmt.Sprintf("provider %s circuit breaker open due to credit exhaustion", pm.provider))
		reasonCode = "provider_credit_exhausted"
	} else if cb.IsForcedOpen() {
		lastErr = core.NewError(core.ErrLLM, fmt.Sprintf("provider %s circuit breaker force-opened", pm.provider))
	} else {
		lastErr = core.NewError(core.ErrLLM, fmt.Sprintf("provider %s circuit breaker open", pm.provider))
	}
	log.Warn().Str("provider", pm.provider).Msg("circuit breaker open, trying next")
	// Record the skip as a fallback so terminal-failure presentation can name
	// the real cause (a capable provider was unavailable) instead of a generic
	// "couldn't get a confident answer". Without this, a breaker-open skip was
	// invisible to the failure presenter.
	if obs := inferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("fallback_triggered", "error",
			"fallback triggered: provider circuit breaker open",
			"A model provider was skipped because its circuit breaker was open after recent failures, so the system tried another model.",
			map[string]any{"provider": pm.provider, "model": pm.model, "reason_code": reasonCode},
		)
	}
	return lastErr
}

// recordAttemptStarted emits the observer "model_attempt_started" event for an
// inference attempt and returns the parent event ID used to nest the attempt's
// finish event. Returns "" when there is no observer. Behavior-preserving
// extraction from completeWithFallback.
func recordAttemptStarted(ctx context.Context, obs InferenceObserver, pm providerModel, inferReq Request, prepared *preparedRequest) string {
	if obs == nil {
		return ""
	}
	attemptStartResources := hostresources.Sample(ctx)
	details := map[string]any{
		"provider":       pm.provider,
		"model":          pm.model,
		"tools":          len(inferReq.Tools),
		"tool_names":     toolNames(inferReq.Tools),
		"host_resources": attemptStartResources,
		"llm_caller":     callerTag(ctx),
	}
	addTraceEnvelope(details, "provider_request", prepared.body)
	if prepared.messageNormalization.Transformer != "" {
		details["tool_message_transformer"] = prepared.messageNormalization.Transformer
		details["tool_message_disposition"] = string(prepared.messageNormalization.Disposition)
		details["tool_message_fidelity"] = string(prepared.messageNormalization.Fidelity)
		if strings.TrimSpace(prepared.messageNormalization.Reason) != "" {
			details["tool_message_reason"] = prepared.messageNormalization.Reason
		}
	}
	parentEventID := obs.RecordEvent("model_attempt_started", "running",
		"starting inference attempt",
		"The system is trying one candidate model for this turn.",
		details,
	)
	obs.IncrementSummaryCounter("inference_attempts", 1)
	obs.SetSummaryField("resource_snapshot", attemptStartResources)
	// The messages actually sent, after context assembly, on the complete AND stream paths. The turn
	// summary keeps the last attempt; each attempt event above keeps its own exact wire body.
	// Only the turn's own inference writes it: a judge in the same turn shares this observer and
	// would otherwise replace the turn's prompt with the judge's.
	if callerTag(ctx) == core.LLMCallerPipeline {
		obs.SetSummaryField("request_messages_json", captureAssembledPrompt(inferReq.Messages))
	}
	return parentEventID
}

// toolNames lists the tool names in wire order. The local chat templates render the tools at the
// start of the prompt, so a change in this list from one call to the next is a KV-cache prefix miss.
func toolNames(tools []ToolDef) []string {
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Function.Name
	}
	return names
}

// completePreparedWithToolRetry runs a prepared inference call and, for
// no-escalate (direct measurement) requests that the provider rejects due to
// unsupported structured tools, retries the same target once without tools so
// the benchmark measures the model instead of a pre-call eligibility failure.
// It returns the request body that produced the returned result so a failed
// attempt's diagnostic record carries the EXACT bytes the provider rejected —
// in the no-tools retry case that is the re-prepared body, not the original.
// Behavior-preserving extraction from completeWithFallback.
func completePreparedWithToolRetry(ctx context.Context, client *Client, req *Request, pm providerModel, inferReq Request, prepared *preparedRequest) (*Response, []byte, []byte, error) {
	requestBody := prepared.body
	resp, rawResponse, err := client.completePrepared(ctx, prepared, inferReq.Model, inferReq.ModelCallTimeout)
	if err != nil && req.NoEscalate && len(inferReq.Tools) > 0 && requestRejectedUnsupportedTools(err, rawResponse) {
		log.Info().Str("provider", pm.provider).Str("model", pm.model).Int("tools", len(inferReq.Tools)).Msg("provider rejected structured tools during direct measurement; retrying same target without tools")
		retryReq := inferReq
		retryReq.Tools = nil
		retryPrepared, prepErr := client.prepareRequest(&retryReq, false)
		if prepErr != nil {
			return resp, nil, requestBody, prepErr
		}
		requestBody = retryPrepared.body
		resp, rawResponse, err = client.completePrepared(ctx, retryPrepared, retryReq.Model, retryReq.ModelCallTimeout)
	}
	return resp, rawResponse, requestBody, err
}

// prepareInferenceAttempt builds the per-provider inference request, applies
// tool-eligibility handling, runs text-only image preprocessing, and serializes
// the provider payload. It returns skip=true when the candidate must be passed
// over; a non-nil err in that case carries the failure (and records the observer
// fallback event) so the caller can update lastErr, while skip with a nil err is
// a benign no-error skip (escalation-mode tool incompatibility).
// Behavior-preserving extraction from completeWithFallback.
func (s *Service) prepareInferenceAttempt(ctx context.Context, req *Request, client *Client, pm providerModel, hasFallbackRemaining bool) (*preparedRequest, Request, error, bool) {
	// Set the model for this provider.
	inferReq := *req
	inferReq.Model = pm.model
	// Live routing may skip tool-incompatible models and try another
	// candidate. Direct measurement may not: strip the structured tool
	// envelope and still call the requested model so benchmark rows measure
	// the target instead of reporting a pre-call eligibility failure.
	if len(inferReq.Tools) > 0 && !modelSupportsTools(pm.model, s.toolAllowlist, s.toolBlocklist) {
		if req.NoEscalate {
			log.Trace().Str("model", pm.model).Str("provider", pm.provider).Int("tools", len(inferReq.Tools)).Msg("stripping tools for no-escalate tool-incompatible model")
			inferReq.Tools = nil
		} else {
			log.Trace().Str("model", pm.model).Str("provider", pm.provider).Msg("skipping model: does not support tools")
			return nil, inferReq, nil, true
		}
	}
	if inferReq.ModelCallTimeout <= 0 {
		inferReq.ModelCallTimeout = core.ModelCallTimeoutFromCtx(ctx)
	}
	if err := s.preprocessImagesForTextOnlyRoute(ctx, &inferReq, client, pm); err != nil {
		if req.NoEscalate {
			log.Warn().Err(err).Str("provider", pm.provider).Str("model", pm.model).Msg("measured provider image preprocessing failed")
		} else {
			log.Warn().Err(err).Str("provider", pm.provider).Str("model", pm.model).Msg("provider image preprocessing failed, trying next")
		}
		if obs := inferenceObserverFromContext(ctx); obs != nil {
			reasonCode, pressure := classifyInferenceError(err)
			obs.RecordEvent("fallback_triggered", "error",
				"fallback triggered during vision preprocessing",
				"The system could not convert image evidence for a text-only model route.",
				map[string]any{
					"provider":    pm.provider,
					"model":       pm.model,
					"reason_code": reasonCode,
					"llm_caller":  callerTag(ctx),
				},
			)
			obs.SetSummaryField("resource_pressure", pressure)
		}
		return nil, inferReq, err, true
	}
	prepared, err := client.prepareRequest(&inferReq, false)
	if err != nil {
		if req.NoEscalate {
			log.Warn().Err(err).Str("provider", pm.provider).Str("model", pm.model).Msg("measured provider request preparation failed")
		} else {
			log.Warn().Err(err).Str("provider", pm.provider).Str("model", pm.model).Msg("provider request preparation failed, trying next")
		}
		if obs := inferenceObserverFromContext(ctx); obs != nil {
			reasonCode, pressure := classifyInferenceError(err)
			if !req.NoEscalate {
				obs.RecordEvent("fallback_triggered", "error",
					"fallback triggered before provider call",
					"The system could not safely serialize the provider request, so it switched to another model.",
					map[string]any{
						"provider":    pm.provider,
						"model":       pm.model,
						"reason_code": reasonCode,
					},
				)
				if hasFallbackRemaining {
					obs.IncrementSummaryCounter("fallback_count", 1)
				}
			}
			obs.SetSummaryField("resource_pressure", pressure)
		}
		return nil, inferReq, err, true
	}
	return prepared, inferReq, nil, false
}
