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
			X402Enabled:      pc.X402Enabled,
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
	if _, enabled := EffectiveChatHost(cfg); enabled {
		providers = append(providers, *SidecarChatProvider(DefaultChatSidecarPort))
		fallbacks = append(append([]string(nil), fallbacks...), SidecarChatRoutingSpec())
	}
	return providers, fallbacks
}
