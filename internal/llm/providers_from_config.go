package llm

import (
	"strings"

	"github.com/rs/zerolog/log"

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
	// Rates come from the pricing catalog and NOWHERE else. Reading them from each provider's
	// config block is what made the daily spend ceiling inert on every real instance: a
	// serialized roboticus.toml writes cost_per_input_token = 0.0 for every provider, which
	// shadowed the shipped rates, so live installs priced all inference at zero and the ceiling
	// could never fire. One owner means there is no second place to set it and be silently wrong.
	//
	// A malformed instance pricing file leaves the table EMPTY rather than falling back to the
	// seed: every metered provider then reads as unmeasurable and unattended runs refuse it,
	// which is loud and safe. Quietly serving stale seed rates under an operator who believes
	// their edit took effect is neither.
	pricing, perr := core.LoadPricing(core.ConfigDir())
	if perr != nil {
		log.Error().Err(perr).Msg(
			"provider pricing failed to load; every metered provider is now UNMEASURABLE and unattended runs will refuse it until this is fixed")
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
			PromptCaching:    cfg.Cache.PromptCaching,
			PromptCacheTTL:   cfg.Cache.PromptCacheTTL,
			CostPerInputTok:  pricedInput(pricing, name),
			CostPerOutputTok: pricedOutput(pricing, name),
			UnmeteredReason:  pc.UnmeteredReason,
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
		providers, fallbacks = AddBundledChatRoute(cfg, providers, fallbacks)
	}
	return providers, fallbacks
}

// AddBundledChatRoute registers the bundled chat sidecar as a provider and appends it to the
// fallback chain as the floor. It is the one place that adds the floor; the daemon's
// disabled-but-reachable path calls it too.
//
// The floor is a fallback to ANOTHER server. When the chain already routes to the sidecar's
// loopback port under another provider name, the floor only retries the server that just failed,
// so it is not added (loyd RCA, 2026-11-24: primary local-chat and the floor both on
// 127.0.0.1:11436). The check compares endpoints, not names (see loopbackPort), and reads only
// registered providers, so a disabled provider never suppresses the floor.
func AddBundledChatRoute(cfg *core.Config, providers []Provider, fallbacks []string) ([]Provider, []string) {
	sidecarPort := SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)
	urls := make(map[string]string, len(providers))
	for _, p := range providers {
		urls[p.Name] = p.URL
	}
	providers = append(providers, *SidecarChatProvider(sidecarPort))
	for _, spec := range append([]string{cfg.Models.Primary}, fallbacks...) {
		provider, _ := splitModelSpec(strings.TrimSpace(spec))
		if port, ok := loopbackPort(urls[provider]); ok && port == sidecarPort {
			log.Info().Str("route", spec).Int("sidecar_port", sidecarPort).Msg(
				"bundled chat floor not added: the chain already routes to the chat sidecar")
			return providers, fallbacks
		}
	}
	// Name the floor by the REAL resolved GGUF filename, never an opaque placeholder (#28/#2):
	// IsBundledChatRoute keys on the provider prefix so routing is identical, but everything that
	// displays the chain (models diagnostics/list/policy, /status) names the actual model.
	return providers, append(append([]string(nil), fallbacks...), SidecarChatRoutingSpecForSpec(BundledChatFloorSpec(cfg)))
}

// pricedInput / pricedOutput read a provider's rate from the catalog. A provider with no entry
// yields 0, which SpendMeasurable reads as unmeasurable (not free) because the provider is not
// local and carries no unmetered_reason -- so the zero cannot be mistaken for a real price.
func pricedInput(p core.Pricing, provider string) float64 {
	in, _, _ := p.For(provider)
	return in
}

func pricedOutput(p core.Pricing, provider string) float64 {
	_, out, _ := p.For(provider)
	return out
}
