// chat_route_assembly.go holds the boot-time decision about whether the bundled chat host is
// registered as a routing candidate.
//
// It is a separate seam because the decision caused a verified 100% production outage and the fix
// that closed it could not be tested where it landed. 8456c933 fixed the outage with new inline
// logic in buildLLMService; the test that shipped with it drove pruneUnreachableBundledChat -- a
// parallel implementation belonging to the benchmark runtime -- while its name and comment claimed
// to pin the boot path. Nothing covered the code that actually runs at boot (#333).
package daemon

import (
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// assembleChatProviders maps config to the routing providers and fallback chain, deciding whether
// the bundled chat host joins them. `reachable` probes whether anything is actually serving the
// sidecar port; it is injected so the boot decision can be driven from a test in both directions.
//
// The rule, and why it is not the obvious one:
//
// When the host is ENABLED, ProvidersFromConfig registers it and there is nothing to decide.
//
// When it is DISABLED, the original reasoning was that registering it anyway as a last-resort route
// was free, because the breaker would skip a down route. A live probe falsified that. On a config
// with an empty fallback chain, an unpinned call (empty req.Model -- the grounding judge and other
// internal callers) reached this route, the breaker opened on connection-refused, and EVERY message
// request returned 500 while the healthy configured primary was never tried for that call. A route
// to a host we know is not running is not free: discovering it is down happens on the request path.
//
// The stated benefit survives where it can actually pay off. If a sidecar IS listening while the
// flag is off -- someone started one by hand, or an install just enabled it -- the route is
// registered and usable without rebuilding the boot-time router.
func assembleChatProviders(cfg *core.Config, reachable func() bool) ([]llm.Provider, []string) {
	// Single-source the config->routing-provider mapping (shared with the CLI mechanic workspace
	// judge). Registers the bundled local chat host as a routing candidate when enabled.
	providers, fallbacks := llm.ProvidersFromConfig(cfg)
	if _, enabled := llm.EffectiveChatHost(cfg); enabled {
		log.Info().Str("provider", llm.SidecarChatProviderName).Msg("bundled chat host registered as a local routing candidate")
		return providers, fallbacks
	}
	if reachable == nil || !reachable() {
		log.Info().Str("provider", llm.SidecarChatProviderName).
			Msg("bundled chat host is disabled and nothing is serving its port; not registering it as a routing candidate (it would fail on the request path, not skip for free)")
		return providers, fallbacks
	}
	providers = append(providers, *llm.SidecarChatProvider(llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)))
	// Name the last-resort route by the real floor model (e.g. Qwen2.5-1.5B-Instruct-Q4_K_M.gguf),
	// not an opaque placeholder, so /status and /model report the actual model (#28).
	fallbacks = append(append([]string(nil), fallbacks...), llm.SidecarChatRoutingSpecForSpec(llm.BundledChatFloorSpec(cfg)))
	return providers, fallbacks
}
