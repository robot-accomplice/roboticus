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

	// Dedup: collapse concurrent identical requests.
	dedupKey := hashRequest(req)
	return s.dedup.Do(ctx, dedupKey, func() (*Response, error) {
		return s.completeWithFallback(ctx, req)
	})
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

// buildProviderChain constructs the ordered (provider, model) attempt chain for
// a request whose Model has already been resolved: primary first, then each
// fallback with its own provider/model name, deduplicated, then filtered for the
// interactive surface. Each entry pairs a provider with the exact model name to
// send it.
//
// Primary and fallbacks are expected in "provider/model" format (e.g.
// "openai/gpt-4o"). A bare name (no slash) is handled gracefully: a known
// provider name is used with the current model; otherwise it's treated as a
// bare model name and routed through the configured primary provider. If no
// configured route resolves the chain is left empty (configured routes only —
// never a blind fanout across all registered providers), and
// completeWithFallback returns a clean, classified no-model-configured error.
// NoEscalate requests (benchmarks / direct measurement) collapse to the single
// requested route and never fan out; the only error returned is when such an
// explicit model has no available route.
func (s *Service) buildProviderChain(req *Request) ([]providerModel, error) {
	var chain []providerModel
	var primaryModel string

	// Primary: parse "provider/model" from req.Model.
	primaryProvider, primaryModelParsed := splitModelSpec(req.Model)
	if primaryModelParsed != "" {
		// Explicit "provider/model" format — use as-is.
		primaryModel = primaryModelParsed
		chain = append(chain, providerModel{primaryProvider, primaryModel})
	} else if _, ok := s.providers[primaryProvider]; ok {
		// Known provider — use it with its own name as model (unusual case).
		primaryModel = primaryProvider
		chain = append(chain, providerModel{primaryProvider, primaryModel})
	} else if s.primary != "" {
		// Bare model name — route it through the configured primary provider.
		primaryModel = req.Model
		chain = append(chain, providerModel{s.primary, primaryModel})
	} else {
		// No configured primary and the bare name is not a known provider:
		// there is NO configured route for this model. Leave the chain empty
		// and let completeWithFallback return a clean, classified
		// no-model-configured error. We must NOT fan out across all registered
		// providers — attempting an unconfigured model on a provider the
		// operator never configured for it mostly errors and surfaces as a raw
		// barf ("fall back to a model that is not configured").
		primaryModel = req.Model
	}

	// NoEscalate must never fan out across providers or silently test fallbacks:
	// collapse to the single requested route (filtered) without appending the
	// configured fallback chain.
	if req.NoEscalate {
		chain = s.filterInteractiveFallbackChain(req, chain)
		chain = s.filterDeclaredRoute(chain)
		if len(chain) == 0 {
			return nil, core.NewError(core.ErrLLM, fmt.Sprintf("no provider route available for explicit model %q", req.Model))
		}
		return chain[:1], nil
	}

	// Escalating requests append the configured fallback chain and filter for
	// the interactive surface. If no configured route resolves the chain stays
	// empty (no blind fanout) and completeWithFallback classifies it.
	return s.appendFallbackChain(req, chain, primaryModel), nil
}

// appendFallbackChain appends the configured fallback routes (deduplicated)
// to an already-seeded primary chain and applies the interactive-latency
// filter. If no configured route resolves it returns an empty chain rather than
// fanning out across all registered providers (configured routes only). It is
// the cascade tail shared by buildProviderChain (escalating path) and
// buildStreamChain.
func (s *Service) appendFallbackChain(req *Request, chain []providerModel, primaryModel string) []providerModel {
	for _, fb := range s.fallbacks {
		fbProvider, fbModel := splitModelSpec(fb)
		if fbModel == "" {
			// Bare name — if it's a known provider, use the primary model.
			if _, ok := s.providers[fbProvider]; ok {
				fbModel = primaryModel
			} else {
				continue // unknown provider, no model
			}
		}
		// Deduplicate: skip if already in chain.
		dup := false
		for _, existing := range chain {
			if existing.provider == fbProvider && existing.model == fbModel {
				dup = true
				break
			}
		}
		if !dup {
			chain = append(chain, providerModel{fbProvider, fbModel})
		}
	}
	chain = s.filterInteractiveFallbackChain(req, chain)
	chain = s.filterDeclaredRoute(chain)

	// An empty chain here means no configured route resolved. Leave it empty —
	// completeWithFallback returns a clean, classified no-model-configured
	// error. We deliberately do NOT fan out across all registered providers:
	// that attempts unconfigured (model, provider) pairs that mostly error.
	return chain
}

// preferConfiguredPrimaryOverFloor honors an operator-configured, viable primary
// when the metascore router would otherwise drop it to the bundled floor. The floor
// is a last-resort safety net (used when no real model is reachable), not a metascore
// competitor: an operator's explicit primary must not lose routing to it merely for
// lacking efficacy evidence (unrated models default to a mid quality prior, which the
// rated floor beats). This is the narrow "primary configured but never runs" fix — it
// only fires when the router picked the floor AND a viable, non-floor primary exists;
// it never overrides a real (non-floor) router choice, and never overrides when the
// operator's primary is itself the local/bundled route (local-first stays intact).
func preferConfiguredPrimaryOverFloor(routerPick, primary string, providerConfigured func(string) bool) string {
	if primary == "" || routerPick == primary {
		return routerPick
	}
	if !IsBundledChatRoute(routerPick) || IsBundledChatRoute(primary) {
		return routerPick
	}
	if prov, model := splitModelSpec(primary); model != "" && providerConfigured(prov) {
		return primary
	}
	return routerPick
}

// targetFromModelSpec parses a "provider/model" spec back into a RouteTarget for
// routing-decision annotation.
func targetFromModelSpec(spec string) RouteTarget {
	prov, model := splitModelSpec(spec)
	return RouteTarget{Provider: prov, Model: model}
}

// resolveRequestModel resolves req.Model in place before chain construction:
// it honors the no-escalate context flag, applies a context-level model
// override, runs session-aware escalation, falls back to router selection, and
// finally to the configured primary. Behavior-preserving extraction from
// completeWithFallback.
func (s *Service) resolveRequestModel(ctx context.Context, req *Request) {
	if core.NoEscalateFromCtx(ctx) {
		req.NoEscalate = true
	}

	// Context-level model override (set by pipeline when API caller specifies a model).
	if override := core.ModelOverrideFromCtx(ctx); override != "" && req.Model == "" {
		req.Model = override
	}

	// Session-aware escalation: if this session has degraded quality, override
	// the model with a higher-capability one from the fallback chain.
	if req.Model == "" && !req.NoEscalate && s.SessionEscalation != nil {
		if sid := core.SessionIDFromCtx(ctx); sid != "" {
			if shouldEsc, suggested := s.SessionEscalation.ShouldEscalate(sid); shouldEsc && suggested != "" {
				req.Model = suggested
				log.Debug().Str("session", sid).Str("model", suggested).Msg("session escalation triggered")
			}
		}
	}

	// Route: select model if not explicitly set.
	if req.Model == "" {
		picked := s.routeModelFor(req)
		annotateRoutingDecision(ctx, s, req, targetFromModelSpec(picked))
		req.Model = picked
		s.recordModelSelectionFromRequest(ctx, req, req.Model, "routed")
	}
	// Fall back to configured primary if routing didn't produce a model.
	if req.Model == "" && s.primary != "" {
		req.Model = s.primary
	}
}

// routeModelFor is the model-selection decision with no side effects: no routing annotation, no
// selection record. resolveRequestModel adds those; PlannedModel deliberately does not, because
// asking "what would this route to" must not look like a turn that routed.
//
// It exists so the two callers cannot drift. A second copy of this rule elsewhere would be the
// same defect PlannedModel was added to fix: a consumer answering a routing question from
// something other than the router.
func (s *Service) routeModelFor(req *Request) string {
	return preferConfiguredPrimaryOverFloor(
		ModelSpecForTarget(s.router.Select(req)),
		s.primary,
		func(p string) bool { _, ok := s.providers[p]; return ok },
	)
}

// filterAvoidedRoutes drops "provider/model" routes the caller excluded via req.AvoidRoutes
// (F-A5 churn advance), UNLESS that would empty the chain — in which case the avoidance is
// ignored so a request never strands with zero candidates. The order of the surviving
// routes is preserved.
func filterAvoidedRoutes(req *Request, chain []providerModel) []providerModel {
	if len(req.AvoidRoutes) == 0 || len(chain) == 0 {
		return chain
	}
	avoid := make(map[string]bool, len(req.AvoidRoutes))
	for _, r := range req.AvoidRoutes {
		avoid[r] = true
	}
	kept := make([]providerModel, 0, len(chain))
	for _, pm := range chain {
		if !avoid[pm.provider+"/"+pm.model] {
			kept = append(kept, pm)
		}
	}
	if len(kept) == 0 {
		return chain // never strand: all routes avoided -> ignore the avoidance
	}
	return kept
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
			continue
		}

		// Per candidate, not once per turn: measurability is a property of the provider, and a
		// chain can fall from a priced one to an unpriced one. See refuseUnmeasurableSpend.
		if err := s.refuseUnmeasurableSpend(ctx, client.provider, pm); err != nil {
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
		parentEventID := recordAttemptStarted(ctx, obs, pm, inferReq, prepared)

		log.Trace().
			Str("provider", pm.provider).
			Str("model", pm.model).
			Int("tools", len(inferReq.Tools)).
			Str("format", string(client.provider.Format)).
			Msg("sending inference request")

		start := time.Now()
		resp, rawResponse, requestBody, err := completePreparedWithToolRetry(ctx, client, req, pm, inferReq, prepared)
		latencyMs := time.Since(start).Milliseconds()
		if err != nil {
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
