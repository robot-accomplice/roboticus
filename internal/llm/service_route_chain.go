// Code organization: part of package llm, split from service_complete.go (~500-line cap).
// Holds route resolution and attempt-chain construction: which (provider, model) pairs a
// request will try, and in what order. service_complete.go holds the execution loop that
// consumes the chain.

package llm

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"

	"github.com/rs/zerolog/log"
)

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
	} else if s.Primary() != "" {
		// Bare model name — route it through the configured primary provider.
		primaryModel = req.Model
		chain = append(chain, providerModel{s.primaryProviderName(), primaryModel})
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
	for _, fb := range s.Fallbacks() {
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
	deterministicEscalate := false
	deterministicReason := ""
	if req.Model == "" && !req.NoEscalate && s.SessionEscalation != nil {
		if sid := core.SessionIDFromCtx(ctx); sid != "" {
			if shouldEsc, suggested := s.SessionEscalation.ShouldEscalate(sid); shouldEsc && suggested != "" {
				req.Model = suggested
				deterministicEscalate = true
				deterministicReason = "session_escalation:" + suggested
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
	if req.Model == "" {
		if primary := s.Primary(); primary != "" {
			req.Model = primary
		}
	}

	// Shadow-mode auxiliary controller escalation evaluation (KOP-59). Runs
	// asynchronously without blocking or mutating live routing.
	if !req.NoEscalate {
		if ctrl, ctrlModel := s.shadowControllerSnapshot(); ctrl != nil {
			if turnText := lastUserMessageContent(req.Messages); turnText != "" {
				in := ShadowEscalationInput{
					TurnText:              turnText,
					PrimaryRoute:          req.Model,
					DeterministicEscalate: deterministicEscalate,
					DeterministicReason:   deterministicReason,
				}
				go EvaluateShadowEscalation(context.WithoutCancel(ctx), ctrl, ctrlModel, in)
			}
		}
	}
}

func lastUserMessageContent(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			if text := strings.TrimSpace(msgs[i].Content); text != "" {
				return text
			}
		}
	}
	return ""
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
		s.Primary(),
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

// primaryProviderName returns the PROVIDER half of the configured primary
// spec. cfg.Models.Primary is a "provider/model" spec, so a chain builder that
// uses it as a provider name produces a candidate no provider map can satisfy.
// That candidate is then skipped and the turn fails with the generic
// "no providers available" (loyd, 2026-11-21: every benchmark row failed in 3s
// when the model was named bare).
func (s *Service) primaryProviderName() string {
	provider, _ := splitModelSpec(s.Primary())
	return provider
}
