package llm

import (
	"strings"

	"roboticus/internal/core"
)

// ProvidersFromConfig maps the configured providers into routing Providers and
// returns the effective fallback chain, registering the bundled local chat host as
// a routing candidate when it is enabled (so a local-first install can route to it).
//
// It is the SINGLE source for turning core config into routing providers, shared by
// the daemon's full service build (buildLLMService) and any lighter-weight service
// construction (e.g. the CLI mechanic workspace judge), so neither re-implements the
// mapping and they can never drift.
//
// disabled_bundled_providers is honored AUTHORITATIVELY here (F12): a disabled
// provider is dropped from the routing candidates AND the fallback chain
// regardless of how its config block got there (explicit [providers.*], pack, or
// bundled default). This is the single effective-routing boundary, so /api/health
// — which derives from the registered providers — stops listing disabled ones
// too. The provider's config block stays in cfg.Providers (preserved + visible to
// the management UI), so disabling is re-enableable: drop the name from the list.
func ProvidersFromConfig(cfg *core.Config) (providers []Provider, fallbacks []string) {
	if cfg == nil {
		return nil, nil
	}
	disabled := make(map[string]bool, len(cfg.DisabledBundledProviders))
	for _, d := range cfg.DisabledBundledProviders {
		disabled[strings.ToLower(strings.TrimSpace(d))] = true
	}
	for name, pc := range cfg.Providers {
		if disabled[strings.ToLower(name)] {
			continue
		}
		providers = append(providers, Provider{
			Name:             name,
			URL:              pc.URL,
			Format:           APIFormat(pc.Format),
			APIKeyRef:        pc.APIKeyRef,
			ChatPath:         pc.ChatPath,
			BalancePath:      pc.BalancePath,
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
				FixedTemperatureModels:              pc.Behavior.FixedTemperatureModels,
			},
		})
	}
	// Drop disabled providers from the fallback chain too, so a disabled provider
	// referenced in models.fallbacks isn't a dead entry the router has to skip.
	for _, spec := range cfg.Models.Fallback {
		name := spec
		if i := strings.IndexByte(spec, '/'); i >= 0 {
			name = spec[:i]
		}
		if disabled[strings.ToLower(strings.TrimSpace(name))] {
			continue
		}
		fallbacks = append(fallbacks, spec)
	}
	if _, enabled := EffectiveChatHost(cfg); enabled {
		// Honor the configurable chat-sidecar port (ROBOTICUS_CHAT_SIDECAR_PORT) so the
		// inference provider points at the SAME port the sidecar is spawned and validated on.
		// The spawn (chat_sidecar.go) and probe already resolve via the env; this provider had
		// hardcoded DefaultChatSidecarPort, so a co-located instance with a custom port (a
		// soak/test) routed inference to 11436 while its sidecar listened elsewhere -> connection
		// refused. Prod (env unset) still resolves to DefaultChatSidecarPort.
		providers = append(providers, *SidecarChatProvider(SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)))
		// Add the bundled route with the REAL resolved GGUF filename, never the
		// an opaque placeholder (#28/#2): IsBundledChatRoute keys on the provider
		// prefix so routing is identical, but the routing chain — and everything that
		// displays it (models diagnostics/list/policy, /status) — now names the actual
		// model instead of the placeholder the operator must never see.
		fallbacks = append(fallbacks, SidecarChatRoutingSpecForSpec(BundledChatFloorSpec(cfg)))
	}
	return providers, fallbacks
}
