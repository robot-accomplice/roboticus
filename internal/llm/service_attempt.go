// Code organization: part of package llm, split from service_complete.go (~500-line cap).

package llm

import (
	"context"
	"errors"
	"roboticus/internal/core"
	hostsampler "roboticus/internal/hostresources/sampler"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// Shared inference-attempt diagnostic keys and reason codes.
const (
	attemptKeyReasonCode       = "reason_code"
	attemptKeyLatencyMs        = "latency_ms"
	attemptKeyHostResources    = "host_resources"
	attemptKeyResourceSnapshot = "resource_snapshot"
	attemptKeyLLMCaller        = "llm_caller"
	attemptReasonTimeout       = "provider_timeout"
	attemptReasonPressure      = "resource_pressure"
	attemptEventFallback       = "fallback_triggered"
)

// finalizeSuccessfulAttempt tags the response with provider metadata, applies
// response transforms, records quality/latency/cost observations, and emits the
// observer success event for a completed inference attempt.
func (s *Service) finalizeSuccessfulAttempt(ctx context.Context, req *Request, resp *Response, pm providerModel, client *Client, latencyMs int64, obs InferenceObserver, start time.Time, parentEventID string, rawResponse []byte) {
	tagAttemptResponse(resp, pm, client, latencyMs)
	qScore := s.recordDeliveredObservations(req, resp, latencyMs)
	s.recordAttemptUsage(ctx, resp, pm, latencyMs, qScore, obs, start, parentEventID, rawResponse, "ok")
	recordFinalRoute(obs, resp, pm)
}

// tagAttemptResponse tags the response with provider metadata so the pipeline
// can make routing decisions (confidence evaluation, escalation) at its layer.
func tagAttemptResponse(resp *Response, pm providerModel, client *Client, latencyMs int64) {
	resp.Provider = pm.provider
	resp.IsLocal = client.provider.IsLocal
	resp.LatencyMs = latencyMs
}

// recordDeliveredObservations applies response transforms (strip <think>
// blocks, injection markers, etc.) and records quality and latency for model
// routing feedback. It runs only for the response the caller receives.
func (s *Service) recordDeliveredObservations(req *Request, resp *Response, latencyMs int64) float64 {
	if s.transforms != nil {
		resp.Content = s.transforms.Apply(resp.Content)
	}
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
	return qScore
}

// recordAttemptUsage records the cost row and the model_attempt_finished event
// for every attempt that got a response, delivered ("ok") or not ("rejected").
// Rule 13: on loyd (turn 0d2e2cba, 2026-11-18) rejected attempts recorded no
// tokens, so the turn's real prompt cost was hidden.
func (s *Service) recordAttemptUsage(ctx context.Context, resp *Response, pm providerModel, latencyMs int64, qScore float64, obs InferenceObserver, start time.Time, parentEventID string, rawResponse []byte, status string) {
	timings, hasTimings := ParseRuntimeTimings(rawResponse)
	if resp != nil && resp.Usage.CacheReadTokens == 0 && hasTimings && timings.CacheN > 0 {
		resp.Usage.CacheReadTokens = timings.CacheN
	}
	// The cost row carries the turn id from the context. Before this, every
	// inference_costs row had an empty turn_id. Read the value now: the
	// background worker runs with its own context.
	pName := pm.provider
	costSource, costJobID := CostSourceFromContext(ctx)
	costMeta := CostMetadata{
		TurnID:  core.TurnIDFromCtx(ctx),
		Latency: latencyMs,
		Quality: qScore,
	}
	s.bgWorker.Submit("recordCost", func(bgCtx context.Context) {
		s.recordCostWithMeta(WithCostSource(bgCtx, costSource, costJobID), pName, resp, costMeta)
	})

	log.Debug().Str("provider", pm.provider).Str("model", resp.Model).Str("status", status).Int("tokens_in", resp.Usage.InputTokens).Int("tokens_out", resp.Usage.OutputTokens).Int64(attemptKeyLatencyMs, latencyMs).Msg("inference completed")
	if obs == nil {
		return
	}
	attemptEndResources := hostsampler.Sample(ctx)
	details := map[string]any{
		"provider":              pm.provider,
		"model":                 resp.Model,
		"tokens_in":             resp.Usage.InputTokens,
		"tokens_out":            resp.Usage.OutputTokens,
		attemptKeyLatencyMs:     latencyMs,
		"is_local":              resp.IsLocal,
		"finish_reason":         resp.FinishReason,
		attemptKeyHostResources: attemptEndResources,
	}
	if resp.Usage.CacheCreationTokens > 0 {
		details["cache_creation_tokens"] = resp.Usage.CacheCreationTokens
	}
	if resp.Usage.CacheReadTokens > 0 {
		details["cache_read_tokens"] = resp.Usage.CacheReadTokens
	}
	// Surface the runtime's own phase split as first-class fields so two questions are
	// queryable per attempt: single-slot prefix-cache reuse (cache_n reused / prompt_n
	// re-evaluated), and WHERE THE LATENCY WENT (prompt evaluation against generation).
	// Both were recoverable before only by re-parsing the raw provider response.
	if hasTimings {
		details["kv_cache_n"] = timings.CacheN
		details["kv_prompt_n"] = timings.PromptN
		details["kv_prompt_ms"] = timings.PromptMs
		details["prefill_tokens_per_sec"] = timings.PromptPerSecond
		details["decode_n"] = timings.PredictedN
		details["decode_ms"] = timings.PredictedMs
		details["decode_tokens_per_sec"] = timings.PredictedPerSecond
	}
	addTraceEnvelope(details, "provider_response", rawResponse)
	summary, userSummary := "inference attempt succeeded", "One model candidate completed successfully."
	if status != "ok" {
		summary, userSummary = "inference attempt "+status, "One model candidate answered, and the system did not deliver that answer."
	}
	obs.RecordTimedEvent("model_attempt_finished", status, summary, userSummary, start, parentEventID, details)
	obs.SetSummaryField(attemptKeyResourceSnapshot, attemptEndResources)
}

// recordFinalRoute records which route produced the delivered response.
func recordFinalRoute(obs InferenceObserver, resp *Response, pm providerModel) {
	if obs == nil {
		return
	}
	obs.SetSummaryField("final_model", resp.Model)
	obs.SetSummaryField("final_provider", pm.provider)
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
	return reason == attemptReasonTimeout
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
	attemptEndResources := hostsampler.Sample(ctx)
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
			"provider":              pm.provider,
			"model":                 pm.model,
			"error":                 err.Error(),
			attemptKeyReasonCode:    reasonCode,
			attemptKeyHostResources: attemptEndResources,
		}
		// Deadline-timeout self-diagnosis (Rule 14): record WHERE the time went and
		// how long elapsed, so a "provider_timeout" is diagnosable from this one
		// event instead of "no stage detail recorded".
		if isDeadlineTimeoutError(err) {
			details["timeout_stage"] = inferenceTimeoutStage(rawResponse)
			details["elapsed_ms"] = time.Since(start).Milliseconds()
			if dl, ok := ctx.Deadline(); ok {
				details["deadline_at"] = dl.UTC().Format(time.RFC3339)
				details["deadline_overrun_ms"] = time.Since(dl).Milliseconds()
			}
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
		details[attemptKeyLatencyMs] = time.Since(start).Milliseconds()
		obs.RecordTimedEvent("model_attempt_finished", "error",
			"inference attempt failed",
			eventDescription,
			start, parentEventID, details,
		)
		obs.SetSummaryField(attemptReasonPressure, pressure)
		obs.SetSummaryField(attemptKeyResourceSnapshot, attemptEndResources)
		obs.SetSummaryField("primary_diagnosis", inferPrimaryDiagnosis(reasonCode))
		obs.SetSummaryField("diagnosis_confidence", 0.72)
		if !req.NoEscalate {
			obs.RecordEvent(attemptEventFallback, "error",
				"fallback triggered after provider/model failure",
				"The system switched to another model because the previous one failed.",
				map[string]any{
					"provider":           pm.provider,
					"model":              pm.model,
					attemptKeyReasonCode: reasonCode,
					attemptKeyLLMCaller:  callerTag(ctx),
				},
			)
		}
	}
}

// recordAttemptStarted emits the observer "model_attempt_started" event for an
// inference attempt and returns the parent event ID used to nest the attempt's
// finish event. Returns "" when there is no observer. Behavior-preserving
// extraction from completeWithFallback.
func (s *Service) recordAttemptStarted(ctx context.Context, obs InferenceObserver, pm providerModel, inferReq Request, prepared *preparedRequest) string {
	if obs == nil {
		return ""
	}
	attemptStartResources := hostsampler.Sample(ctx)
	details := map[string]any{
		"provider":              pm.provider,
		"model":                 pm.model,
		"tools":                 len(inferReq.Tools),
		"tool_names":            toolNames(inferReq.Tools),
		attemptKeyHostResources: attemptStartResources,
		attemptKeyLLMCaller:     callerTag(ctx),
	}
	// KOP-201 (Rule 13): the size of THIS attempt against THIS route's window.
	//
	// The turn summary's context_pressure is measured once, before the first attempt, from the
	// session assembly. A tool-calling turn then grows with every round trip, so that one reading
	// does not describe the request that actually overflowed. Recorded live, turn
	// 0b059fbf0e0c43c7ba909d0075e5bf5e: request_assembled_tokens=956 and context_pressure="low",
	// while the 21 attempts sent 2749583 prompt tokens in total and one of them was refused by the
	// provider at 549666 tokens against a 16384-token window.
	//
	// These three fields make the per-attempt footprint readable from the trail, so the next
	// overflow can be attributed to an attempt instead of inferred from a turn total.
	attemptWindow, attemptWindowSource := s.ContextWindowForRoute(pm.provider + "/" + pm.model)
	details["request_tokens"] = RequestTokens(&inferReq)
	details["context_window"] = attemptWindow
	details["window_source"] = attemptWindowSource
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
	obs.SetSummaryField(attemptKeyResourceSnapshot, attemptStartResources)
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
	if window, _ := s.ContextWindowForRoute(pm.provider + "/" + pm.model); window > 0 {
		inferReq.ContextWindow = window
	}
	if inferReq.PromptTokens <= 0 {
		inferReq.PromptTokens = RequestTokens(&inferReq)
	}
	if err := s.preprocessImagesForTextOnlyRoute(ctx, &inferReq, client, pm); err != nil {
		if req.NoEscalate {
			log.Warn().Err(err).Str("provider", pm.provider).Str("model", pm.model).Msg("measured provider image preprocessing failed")
		} else {
			log.Warn().Err(err).Str("provider", pm.provider).Str("model", pm.model).Msg("provider image preprocessing failed, trying next")
		}
		if obs := inferenceObserverFromContext(ctx); obs != nil {
			reasonCode, pressure := classifyInferenceError(err)
			obs.RecordEvent(attemptEventFallback, "error",
				"fallback triggered during vision preprocessing",
				"The system could not convert image evidence for a text-only model route.",
				map[string]any{
					"provider":           pm.provider,
					"model":              pm.model,
					attemptKeyReasonCode: reasonCode,
					attemptKeyLLMCaller:  callerTag(ctx),
				},
			)
			obs.SetSummaryField(attemptReasonPressure, pressure)
		}
		return nil, inferReq, err, true
	}
	assignLocalCacheSlot(ctx, client, &inferReq)
	prepared, err := client.prepareRequest(&inferReq, client.shouldStreamComplete())
	if err != nil {
		if req.NoEscalate {
			log.Warn().Err(err).Str("provider", pm.provider).Str("model", pm.model).Msg("measured provider request preparation failed")
		} else {
			log.Warn().Err(err).Str("provider", pm.provider).Str("model", pm.model).Msg("provider request preparation failed, trying next")
		}
		if obs := inferenceObserverFromContext(ctx); obs != nil {
			reasonCode, pressure := classifyInferenceError(err)
			if !req.NoEscalate {
				obs.RecordEvent(attemptEventFallback, "error",
					"fallback triggered before provider call",
					"The system could not safely serialize the provider request, so it switched to another model.",
					map[string]any{
						"provider":           pm.provider,
						"model":              pm.model,
						attemptKeyReasonCode: reasonCode,
					},
				)
				if hasFallbackRemaining {
					obs.IncrementSummaryCounter("fallback_count", 1)
				}
			}
			obs.SetSummaryField(attemptReasonPressure, pressure)
		}
		return nil, inferReq, err, true
	}
	return prepared, inferReq, nil, false
}

// recordAbandonedAttempt records an attempt the CALLER cancelled. It is not a
// failure, so it must not look like one in the record.
//
// Status is "info", not "error": the provider answered nothing because we
// stopped asking (shutdown, Ctrl-C, a finished benchmark run), and a later
// reader who counts error events must not count our own shutdown as provider
// unhealth. For the same reason it emits NO fallback_triggered event, bumps NO
// fallback_count, and touches NO circuit breaker. Diagnosing from recorded
// state only works while the record means what it says.
func recordAbandonedAttempt(obs InferenceObserver, pm providerModel, err error, start time.Time, parentEventID string) {
	if obs == nil {
		return
	}
	obs.RecordTimedEvent("model_attempt_abandoned", "info",
		"inference attempt abandoned: caller cancelled",
		"The request stopped before the model answered.",
		start, parentEventID, map[string]any{
			"provider":           pm.provider,
			"model":              pm.model,
			"error":              err.Error(),
			attemptKeyReasonCode: "caller_cancelled",
			attemptKeyLatencyMs:  time.Since(start).Milliseconds(),
		},
	)
}
