// Code organization: part of package llm, split from service.go (~500-line cap).

package llm

import (
	"context"
	"errors"
	"fmt"
	"roboticus/internal/core"
	"time"

	"github.com/rs/zerolog/log"
)

func (s *Service) Complete(ctx context.Context, req *Request) (*Response, error) {
	// Empty-message drop (SYS-01-008 message-history analogue). Any
	// system/user/assistant message with blank content that does NOT
	// carry tool calls is a drafting bug — some upstream compactor
	// produced an empty string we should not dispatch. Providers
	// either reject these outright or (worse) accept them and drift
	// the context. Scrub + log loudly so the regression is visible
	// in operator logs.
	req.Messages = dropEmptyMessages(req.Messages, "Service.Complete")

	// Dedup: collapse concurrent identical requests. A request with no key is never
	// shared: an empty key would merge it with every other keyless request.
	key, keyErr := hashRequest(req)
	if keyErr != nil {
		log.Warn().Err(keyErr).Msg("Service.Complete: no dedup key; calling without dedup")
		return s.completeWithFallback(ctx, req)
	}
	resp, shared, err := s.dedup.Do(ctx, key, func() (*Response, error) {
		return s.completeWithFallback(ctx, req)
	})
	if shared {
		recordSharedModelCall(ctx, err)
	}
	return resp, err
}

// recordSharedModelCall makes a shared result visible in the turn trail: this caller ran no
// inference of its own, so without this event the turn shows a response with no attempt behind it.
func recordSharedModelCall(ctx context.Context, err error) {
	obs := inferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	status := "ok"
	if err != nil {
		status = "error"
	}
	obs.RecordEvent("model_call_shared", status,
		"joined an identical in-flight model call; no inference ran for this caller",
		"The system reused an answer that was already being computed.",
		map[string]any{"llm_caller": callerTag(ctx)},
	)
}

// SetPaymentHandler installs an x402 payment handler on every provider client,
// enabling autonomous 402 micropayment retry across the whole service. Passing
// nil disables it. The handler is expected to be treasury-gated (see
// wallet.NewX402HandlerGated); that gating governs x402 micropayments specifically.
// The Service separately enforces the DAILY INFERENCE BUDGET over provider spend: see
// checkInferenceBudget, called on every completion.
func (s *Service) SetPaymentHandler(h PaymentHandler) {
	for _, c := range s.providers {
		c.SetPaymentHandler(h)
	}
}

func (s *Service) completeWithFallback(ctx context.Context, req *Request) (*Response, error) {
	s.resolveRequestModel(ctx, req)

	// The spend ceiling is checked BEFORE the chain is attempted, so an exhausted budget cannot
	// be spent by the first provider and only noticed on the second.
	if err := s.checkInferenceBudget(ctx, s.getDailyInferenceBudget()); err != nil {
		return nil, err
	}

	chain, err := s.buildProviderChain(req)
	if err != nil {
		return nil, err
	}
	// F-A5: honor routes the agent loop excluded after a no-progress churn, so the next
	// inference advances to a fallback instead of re-churning the dead route.
	chain = filterAvoidedRoutes(req, chain)

	log.Debug().Int("chain_len", len(chain)).Str("model", req.Model).Msg("inference chain built")
	s.recordRoutingChainBuilt(ctx, req, chain)

	var lastErr error
	var held *heldReply

	for i, pm := range chain {
		hasFallbackRemaining := i < len(chain)-1
		resp, attemptHeld, attemptErr, stop := s.attemptProviderCandidate(ctx, req, pm, len(chain), hasFallbackRemaining)
		if resp != nil {
			return resp, nil
		}
		if attemptHeld != nil && held == nil {
			held = attemptHeld
		}
		if attemptErr != nil {
			lastErr = attemptErr
		}
		if stop {
			break
		}
	}

	if held != nil {
		return s.deliverHeldReply(ctx, held), nil
	}
	return s.finalizeFallbackFailure(ctx, req, lastErr)
}

func (s *Service) recordRoutingChainBuilt(ctx context.Context, req *Request, chain []providerModel) {
	obs := inferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	candidates := make([]string, 0, len(chain))
	for _, pm := range chain {
		candidates = append(candidates, pm.provider+"/"+pm.model)
	}
	obs.RecordEvent("routing_chain_built", "ok",
		"inference chain built",
		"The system assembled a model/provider fallback chain for this turn.",
		s.routingChainEventDetails(req, candidates),
	)
}

func (s *Service) attemptProviderCandidate(ctx context.Context, req *Request, pm providerModel, chainLen int, hasFallbackRemaining bool) (*Response, *heldReply, error, bool) {
	client, ok := s.providers[pm.provider]
	if !ok {
		log.Error().Str("provider", pm.provider).Str("model", pm.model).Msg("route candidate names an unconfigured provider")
		return nil, nil, core.NewError(core.ErrLLM, fmt.Sprintf("route candidate %q names a provider that is not configured", pm.provider+"/"+pm.model)), false
	}
	if err := s.refuseUnmeasurableSpend(ctx, client.provider, pm); err != nil {
		return nil, nil, err, false
	}
	if err := s.checkAgencyCloudAllowed(ctx, client.provider, pm); err != nil {
		return nil, nil, err, false
	}

	cb := s.breakers.Get(pm.provider)
	trackBreaker := !req.NoEscalate
	soleLocalRoute := chainLen == 1 && client.provider.IsLocal
	if trackBreaker {
		if err := breakerSkipError(ctx, cb, pm, soleLocalRoute); err != nil {
			return nil, nil, err, false
		}
	}

	prepared, inferReq, perr, skip := s.prepareInferenceAttempt(ctx, req, client, pm, hasFallbackRemaining)
	if skip {
		return nil, nil, perr, false
	}
	obs := inferenceObserverFromContext(ctx)
	if err := s.guardContextCapacity(&inferReq, pm); err != nil {
		recordContextCapacityRefusal(obs, pm, err, hasFallbackRemaining)
		return nil, nil, err, false
	}

	logAttemptSend(ctx, pm, inferReq)
	parentEventID := s.recordAttemptStarted(ctx, obs, pm, inferReq, prepared)
	log.Trace().
		Str("provider", pm.provider).
		Str("model", pm.model).
		Int("tools", len(inferReq.Tools)).
		Str("format", string(client.provider.Format)).
		Msg("sending inference request")

	callCtx, leave, yerr := s.priority.enter(ctx, client.provider.IsLocal)
	if yerr != nil {
		recordAbandonedAttempt(obs, pm, yerr, time.Now(), parentEventID)
		return nil, nil, yerr, true
	}
	start := time.Now()
	resp, rawResponse, requestBody, err := completePreparedWithRetries(callCtx, client, req, pm, inferReq, prepared)
	leave()
	err = yieldedErr(callCtx, err)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		return nil, nil, err, s.handleAttemptError(ctx, req, err, pm, cb, trackBreaker, client.provider.IsLocal, hasFallbackRemaining, obs, start, parentEventID, rawResponse, requestBody)
	}

	s.recordBreakerSuccess(cb, pm.provider, trackBreaker, soleLocalRoute)
	if req.ToolChoice == ToolChoiceRequired && clientHonorsRequiredToolChoice(client, pm.model) && len(resp.ToolCalls) == 0 {
		h := s.handleIgnoredRequiredToolChoice(ctx, req, resp, pm, client, latencyMs, hasFallbackRemaining, obs, start, parentEventID, rawResponse)
		return nil, h, nil, false
	}

	recordMalformedToolEmission(obs, resp, pm)
	s.finalizeSuccessfulAttempt(ctx, req, resp, pm, client, latencyMs, obs, start, parentEventID, rawResponse)
	return resp, nil, nil, false
}

func (s *Service) handleAttemptError(ctx context.Context, req *Request, err error, pm providerModel, cb *CircuitBreaker, trackBreaker, isLocal, hasFallbackRemaining bool, obs InferenceObserver, start time.Time, parentEventID string, rawResponse, requestBody []byte) bool {
	if callerCancelled(err) || errors.Is(err, ErrYieldedToTurn) {
		recordAbandonedAttempt(obs, pm, err, start, parentEventID)
		return true
	}
	wasCreditTripped := trackBreaker && cb.IsCreditTripped()
	recordFailedAttempt(ctx, req, err, pm, cb, trackBreaker, isLocal, hasFallbackRemaining, obs, start, parentEventID, rawResponse, requestBody)
	if trackBreaker && !wasCreditTripped && cb.IsCreditTripped() {
		s.persistFundingTrip(pm.provider)
	}
	return false
}

func (s *Service) recordBreakerSuccess(cb *CircuitBreaker, provider string, trackBreaker, soleLocalRoute bool) {
	if !trackBreaker {
		return
	}
	wasCreditTripped := cb.IsCreditTripped()
	cb.RecordSuccess()
	if soleLocalRoute {
		cb.RecoverFromHealth()
	}
	if wasCreditTripped && !cb.IsCreditTripped() {
		s.clearFundingTrip(provider)
	}
}

func (s *Service) handleIgnoredRequiredToolChoice(ctx context.Context, req *Request, resp *Response, pm providerModel, client *Client, latencyMs int64, hasFallbackRemaining bool, obs InferenceObserver, start time.Time, parentEventID string, rawResponse []byte) *heldReply {
	recordIgnoredRequiredToolChoice(obs, resp, pm)
	tagAttemptResponse(resp, pm, client, latencyMs)
	s.recordAttemptUsage(ctx, resp, pm, latencyMs, qualityFromResponse(resp), obs, start, parentEventID, rawResponse, "rejected")
	if hasFallbackRemaining {
		log.Warn().Str("provider", pm.provider).Str("model", pm.model).Msg("model ignored tool_choice=required, trying next provider")
		if obs != nil && !req.NoEscalate {
			obs.RecordEvent("fallback_triggered", "warning",
				"fallback triggered: model ignored required tool choice",
				"A model answered without the required tool call, so the system tried another model.",
				map[string]any{"provider": pm.provider, "model": pm.model, "reason_code": requiredToolChoiceUnmetReason(resp)},
			)
		}
	}
	return &heldReply{req: req, resp: resp, pm: pm, latencyMs: latencyMs}
}

func (s *Service) finalizeFallbackFailure(ctx context.Context, req *Request, lastErr error) (*Response, error) {
	if lastErr == nil {
		return nil, core.NewError(core.ErrLLM, "no providers available")
	}
	if req != nil && req.NoEscalate {
		log.Debug().Err(lastErr).Msg("measured LLM provider failed")
		return nil, lastErr
	}
	if callerCancelled(lastErr) {
		log.Debug().Err(lastErr).Msg("inference abandoned: caller cancelled")
		return nil, lastErr
	}
	log.Error().Err(lastErr).Msg("all LLM providers failed")
	recordTerminalInferenceFailureCaller(ctx, lastErr)
	return nil, core.WrapError(core.ErrLLM, "all providers failed", lastErr)
}

// heldReply is a model answer that did not meet tool_choice=required. It is
// delivered when no later route answers.
type heldReply struct {
	req       *Request
	resp      *Response
	pm        providerModel
	latencyMs int64
}

// requiredToolChoiceUnmetReason says why a reply had no tool call. A reply cut
// at the output cap is truncation, not a model that ignored the instruction.
func requiredToolChoiceUnmetReason(resp *Response) string {
	if resp.FinishReason == FinishReasonLength {
		return "model_truncated_under_required_tool_choice"
	}
	return "model_ignored_required_tool_choice"
}

// deliverHeldReply delivers a held reply. Its usage was recorded when it was
// rejected, so this records only the delivery and the accepted event.
func (s *Service) deliverHeldReply(ctx context.Context, h *heldReply) *Response {
	s.recordDeliveredObservations(h.req, h.resp, h.latencyMs)
	obs := inferenceObserverFromContext(ctx)
	recordMalformedToolEmission(obs, h.resp, h.pm)
	recordFinalRoute(obs, h.resp, h.pm)
	reason := requiredToolChoiceUnmetReason(h.resp)
	log.Warn().Str("provider", h.pm.provider).Str("model", h.pm.model).Str("reason_code", reason).Msg("delivering reply without the required tool call")
	if obs != nil {
		obs.RecordEvent("required_tool_choice_unmet_accepted", "warning",
			"delivered a reply without the required tool call",
			"The model answered without calling a tool. No other model answered, so the system delivered that answer.",
			map[string]any{"provider": h.pm.provider, "model": h.pm.model, "reason_code": reason, "finish_reason": h.resp.FinishReason},
		)
	}
	return h.resp
}

func callerCancelled(err error) bool {
	return errors.Is(err, context.Canceled)
}

// HasAlternateRoute reports whether a request like req, sent after the caller avoids
// route ("provider/model") on top of req.AvoidRoutes, would reach a different
// registered route. The agent loop asks this before it advances off a churning
// route: filterAvoidedRoutes never strands a request, so on a one-route chain the
// avoidance is ignored and the same model runs again (foundation RCA CC-1). The
// chain is built the same way completeWithFallback builds it, so role, weight and
// NoEscalate filters apply. req is not modified.
func (s *Service) HasAlternateRoute(req *Request, route string) bool {
	probe := *req
	probe.Model = route
	chain, err := s.buildProviderChain(&probe)
	if err != nil {
		return false
	}
	const maxAvoidMapHint = 1024
	avoidCap := len(req.AvoidRoutes)
	if avoidCap < 0 {
		avoidCap = 0
	} else if avoidCap > maxAvoidMapHint {
		avoidCap = maxAvoidMapHint
	}
	avoid := make(map[string]bool, avoidCap+1)
	avoid[route] = true
	for _, r := range req.AvoidRoutes {
		avoid[r] = true
	}
	for _, pm := range chain {
		if _, ok := s.providers[pm.provider]; ok && !avoid[pm.provider+"/"+pm.model] {
			return true
		}
	}
	return false
}
