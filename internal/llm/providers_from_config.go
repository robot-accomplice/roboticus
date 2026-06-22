package llm

import "roboticus/internal/core"

// ProvidersFromConfig maps the configured providers into routing Providers and
// returns the effective fallback chain, registering the bundled local chat host as
// a routing candidate when it is enabled (so a local-first install can route to it).
//
// It is the SINGLE source for turning core config into routing providers, shared by
// the daemon's full service build (buildLLMService) and any lighter-weight service
// construction (e.g. the CLI mechanic workspace judge), so neither re-implements the
// mapping and they can never drift.
func ProvidersFromConfig(cfg *core.Config) (providers []Provider, fallbacks []string) {
	if cfg == nil {
		return nil, nil
	}
	for name, pc := range cfg.Providers {
		providers = append(providers, Provider{
			Name:             name,
			URL:              pc.URL,
			Format:           APIFormat(pc.Format),
			APIKeyRef:        pc.APIKeyRef,
			ChatPath:         pc.ChatPath,
			EmbeddingPath:    pc.EmbeddingPath,
			EmbeddingModel:   pc.EmbeddingModel,
			IsLocal:          pc.IsLocal,
			CostPerInputTok:  pc.CostPerInputToken,
			CostPerOutputTok: pc.CostPerOutputToken,
			AuthHeader:       pc.AuthHeader,
			ExtraHeaders:     pc.ExtraHeaders,
			TPMLimit:         pc.TPMLimit,
			RPMLimit:         pc.RPMLimit,
			TimeoutSecs:      pc.TimeoutSecs,
			Behavior: ProviderBehavior{
				RequireReasoningContentForToolCalls: pc.Behavior.RequiresReasoningContentForToolCalls(),
				RejectImageContent:                  pc.Behavior.RejectsImageContent(),
				RejectRequiredToolChoice:            pc.Behavior.RejectsRequiredToolChoice(),
			},
		})
	}
	fallbacks = cfg.Models.Fallback
	// Always register the bundled local chat host as a routing candidate + LAST-RESORT
	// fallback, regardless of the enable flag, so it can be ACTIVATED at runtime (enable
	// or model-swap) without a daemon restart. The router is built once at boot with no
	// runtime add-target seam; an always-present route avoids needing one. When the host
	// is disabled the sidecar isn't running, so the route is down and the breaker skips
	// it — and because it is appended LAST it is only ever tried when every configured
	// route is exhausted, so a never-enabled host pays no routing cost in practice (and
	// when enabled it is a genuine local backstop if all cloud routes fail).
	providers = append(providers, *SidecarChatProvider(DefaultChatSidecarPort))
	fallbacks = append(append([]string(nil), fallbacks...), SidecarChatRoutingSpec())
	return providers, fallbacks
}
