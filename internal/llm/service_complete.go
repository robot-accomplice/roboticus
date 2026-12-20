// Code organization: part of package llm, split from service.go (~500-line cap).

package llm

import (
	"context"
	"errors"
	"fmt"
	"kopos/internal/core"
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
	if err := s.checkInferenceBudget(ctx, s.dailyInferenceBudget); err != nil {
		return nil, err
	}

	chain, err := s.buildProviderChain(req)
	if err != nil {
		return nil, err
	}
	// F-A5: honor routes the agent loop excluded after a no-progress churn, so the next
	// inference advances to a fallback instead of re-churning the dead route.
	chain = filterAvoidedRoutes(req, chain)

	var lastErr error
	var held *heldReply

	log.Debug().Int("chain_len", len(chain)).Str("model", req.Model).Msg("inference chain built")
	if obs := inferenceObserverFromContext(ctx); obs != nil {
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

	for i, pm := range chain {
		client, ok := s.providers[pm.provider]
		if !ok {
			// A candidate naming a provider that was never registered is a
			// ROUTING defect, not an absent route. Skipping it silently left
			// lastErr nil and the turn ended on the generic
			// "no providers available", which names neither the candidate nor
			// the reason. Record it so the failure is diagnosable from the log.
			lastErr = core.NewError(core.ErrLLM, fmt.Sprintf("route candidate %q names a provider that is not configured", pm.provider+"/"+pm.model))
			log.Error().Str("provider", pm.provider).Str("model", pm.model).Msg("route candidate names an unconfigured provider")
			continue
		}

		// Per candidate, not once per turn: measurability is a property of the provider, and a
		// chain can fall from a priced one to an unpriced one. See refuseUnmeasurableSpend.
		if err := s.refuseUnmeasurableSpend(ctx, client.provider, pm); err != nil {
			lastErr = err
			continue
		}

		// KOP-50: autonomous agency paid-cloud circuit guard. Checked per candidate so local
		// routes still run free while cloud fallback candidates are refused when over budget.
		if err := s.checkAgencyCloudAllowed(ctx, client.provider, pm); err != nil {
			lastErr = err
			continue
		}

		cb := s.breakers.Get(pm.provider)
		trackBreaker := !req.NoEscalate
		// A sole local route has no failover to offer, so its breaker must not
		// block on an ordinary (slow/timed-out) trip — see breakerSkipError.
		soleLocalRoute := len(chain) == 1 && client.provider.IsLocal
		// fallback_count counts real fallback HOPS: a failed attempt is only a
		// fallback when a later candidate remains to try. On the last (or sole)
		// candidate a failure is terminal, not a fallback — otherwise a sole-local
		// turn reports a phantom "fallbacks=1".
		hasFallbackRemaining := i < len(chain)-1
		if trackBreaker {
			if err := breakerSkipError(ctx, cb, pm, soleLocalRoute); err != nil {
				lastErr = err
				continue
			}
		}

		prepared, inferReq, perr, skip := s.prepareInferenceAttempt(ctx, req, client, pm, hasFallbackRemaining)
		if skip {
			if perr != nil {
				lastErr = perr
			}
			continue
		}
		obs := inferenceObserverFromContext(ctx)

		// KOP-201: refuse a request larger than this route's context window BEFORE it is sent.
		// Measured on the PREPARED request, which is the message list that will go out. Recorded
		// as a skipped candidate, not a started attempt, so the trail shows no phantom inference.
		if err := s.guardContextCapacity(&inferReq, pm); err != nil {
			recordContextCapacityRefusal(obs, pm, err, hasFallbackRemaining)
			lastErr = err
			continue
		}

		logAttemptSend(ctx, pm, inferReq)
		parentEventID := s.recordAttemptStarted(ctx, obs, pm, inferReq, prepared)

		log.Trace().
			Str("provider", pm.provider).
			Str("model", pm.model).
			Int("tools", len(inferReq.Tools)).
			Str("format", string(client.provider.Format)).
			Msg("sending inference request")

		// A background call on a local route yields to the user's turn: refused here while a turn
		// call runs, or cancelled in flight when one starts. See turnPriority.
		callCtx, leave, yerr := s.priority.enter(ctx, client.provider.IsLocal)
		if yerr != nil {
			recordAbandonedAttempt(obs, pm, yerr, time.Now(), parentEventID)
			lastErr = yerr
			break
		}
		start := time.Now()
		resp, rawResponse, requestBody, err := completePreparedWithRetries(callCtx, client, req, pm, inferReq, prepared)
		leave()
		err = yieldedErr(callCtx, err)
		latencyMs := time.Since(start).Milliseconds()
		if err != nil {
			// A CANCELLED caller is not a failed provider, and the chain cannot
			// outlive the context, so a cancellation is TERMINAL here. The same
			// predicate already guarded the terminal return below; it is hoisted
			// into the loop because the late guard suppressed only the final ERROR
			// log while the loop kept running. Recording a cancellation as a failed
			// attempt is wrong three times over: it writes a provider failure
			// against a model that never failed (and the capability-evidence record
			// counts it), it emits fallback_triggered and drives the next candidate
			// into the SAME dead context (a phantom ~9ms "attempt"), and it calls
			// cb.RecordFailure() on a healthy provider for our own shutdown.
			// RCA 2026-11-23: a deploy pkill cancelled two in-flight turns and both
			// produced exactly that record.
			// A background call that yielded to a turn is cancelled by design, not a failed
			// provider: same terminal handling as a cancelled caller.
			if callerCancelled(err) || errors.Is(err, ErrYieldedToTurn) {
				recordAbandonedAttempt(obs, pm, err, start, parentEventID)
				lastErr = err
				break
			}
			wasCreditTripped := trackBreaker && cb.IsCreditTripped()
			recordFailedAttempt(ctx, req, err, pm, cb, trackBreaker, client.provider.IsLocal, hasFallbackRemaining, obs, start, parentEventID, rawResponse, requestBody)
			// Persist funding state on the transition INTO credit-exhaustion so
			// routing keeps avoiding this provider across restarts (anchored to the
			// first trip, not refreshed each skipped attempt).
			if trackBreaker && !wasCreditTripped && cb.IsCreditTripped() {
				s.persistFundingTrip(pm.provider)
			}
			lastErr = err
			continue
		}

		if trackBreaker {
			// Detect a successful credit-recovery probe: the provider was credit-
			// exhausted and a probe just succeeded (top-up). Clear durable funding
			// state so routing fully restores it.
			wasCreditTripped := cb.IsCreditTripped()
			cb.RecordSuccess()
			// A sole local route whose ordinary breaker was open just served a real
			// request successfully — stronger evidence of health than a /health probe
			// — so clear the stale trip (credit/force-open are preserved by
			// RecoverFromHealth) instead of leaving the breaker perpetually "open"
			// while it serves fine.
			if soleLocalRoute {
				cb.RecoverFromHealth()
			}
			if wasCreditTripped && !cb.IsCreditTripped() {
				s.clearFundingTrip(pm.provider)
			}
		}

		// tool_choice=required was set, the provider honors it, and the model
		// answered without a tool call. The tokens were spent, so record the usage.
		// Trust the model: hold the reply. Try a later route only when one exists,
		// and deliver the held reply when no later route answers. On loyd
		// (2026-11-18, turns 554ea9c0 and 0d2e2cba) the only model was rejected
		// here and the turn failed with nothing to fall back to.
		if req.ToolChoice == ToolChoiceRequired && clientHonorsRequiredToolChoice(client, pm.model) && len(resp.ToolCalls) == 0 {
			recordIgnoredRequiredToolChoice(obs, resp, pm)
			tagAttemptResponse(resp, pm, client, latencyMs)
			s.recordAttemptUsage(ctx, resp, pm, latencyMs, qualityFromResponse(resp), obs, start, parentEventID, rawResponse, "rejected")
			if held == nil {
				held = &heldReply{req: req, resp: resp, pm: pm, latencyMs: latencyMs}
			}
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
			continue
		}

		// RCA instrumentation (Rule 14): record a raw parser-rejected tool-call
		// emission BEFORE the agent-layer LittleLamb backstop, so the malformed-
		// emission rate is reconstructable and measurable from recorded state.
		recordMalformedToolEmission(obs, resp, pm)
		s.finalizeSuccessfulAttempt(ctx, req, resp, pm, client, latencyMs, obs, start, parentEventID, rawResponse)
		return resp, nil
	}

	if held != nil {
		return s.deliverHeldReply(ctx, held), nil
	}

	if lastErr != nil {
		if req != nil && req.NoEscalate {
			// Expected, already-returned outcome for a measured (NoEscalate)
			// call — e.g. a provider timeout during a soak measurement. The
			// caller gets lastErr and decides how to surface it; logging at
			// ERROR here spams the operator's console (global logger → stderr)
			// and corrupts progress UIs.
			log.Debug().Err(lastErr).Msg("measured LLM provider failed")
			return nil, lastErr
		}
		// A CANCELLED caller is not a failed provider. Shutdown, Ctrl-C and a finished
		// benchmark run all cancel in-flight requests, and reporting that as "all LLM
		// providers failed" is wrong twice over: no provider failed, and the line lands at
		// ERROR on the operator's console at exactly the moment a run is printing its
		// results. It also recorded a TERMINAL INFERENCE FAILURE, which puts shutdown noise
		// into the recorded state that later analysis counts as real failures. Diagnosing
		// from recorded state only works while the record means what it says.
		if callerCancelled(lastErr) {
			log.Debug().Err(lastErr).Msg("inference abandoned: caller cancelled")
			return nil, lastErr
		}
		log.Error().Err(lastErr).Msg("all LLM providers failed")
		recordTerminalInferenceFailureCaller(ctx, lastErr)
		return nil, core.WrapError(core.ErrLLM, "all providers failed", lastErr)
	}
	return nil, core.NewError(core.ErrLLM, "no providers available")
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
	avoid := make(map[string]bool, len(req.AvoidRoutes)+1)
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
