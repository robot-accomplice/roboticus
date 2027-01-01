// Code organization: benchmark-runtime provider construction + reachability pruning,
// split from benchmark_runtime.go by responsibility (~500-line cap).

package daemon

import (
	"context"
	"net/http"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// benchmarkProviders returns the routing providers for a standalone benchmark run.
//
// It DELEGATES the config->provider mapping to llm.ProvidersFromConfig, which declares itself the
// SINGLE source for that mapping "so neither re-implements the mapping and they can never drift".
// This function used to hand-roll the identical struct literal, and had already drifted twice by the
// time the audit found it (KOP-101 (#335)):
//
//   - cfg.DisabledBundledProviders was never checked, so `models exercise <disabled-provider>` would
//     dispatch real, billable API calls to a provider the operator had explicitly turned off.
//   - X402Enabled was dropped entirely, so micropayment config was silently absent from every
//     benchmark run.
//
// Nothing enforced the mirroring, so every field added upstream had to be copied here by hand. Now
// there is nothing to copy. What stays local is the part that is genuinely benchmark-specific: this
// runtime registers the bundled-llama.cpp route even when the host is DISABLED, because
// `models exercise bundled-llama.cpp/<gguf>` must be able to benchmark a host the operator has not
// turned on, and pruneUnreachableBundledChat then drops it if nothing is actually serving the port.
// The daemon's boot path deliberately does the opposite (see assembleChatProviders): registering an
// unreachable route there costs the request path, which is what caused the outage in KOP-99 (#333).
func benchmarkProviders(cfg *core.Config) []llm.Provider {
	providers, _ := llm.ProvidersFromConfig(cfg)
	// ProvidersFromConfig registers the sidecar only when the host is ENABLED. A benchmark of a
	// disabled host is a legitimate thing to ask for, so add it here when it is absent; the
	// reachability prune is what keeps this honest.
	if _, enabled := llm.EffectiveChatHost(cfg); !enabled {
		providers = append(providers, *llm.SidecarChatProvider(llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)))
	}
	return providers
}

// pruneUnreachableBundledChat drops the daemon-synthesized bundled-llama.cpp provider
// when no sidecar is actually serving its port (e.g. `models exercise` run with the
// daemon down). Without this, the provider is registered but every prompt fails with
// a raw "connection refused" mid-warmup; dropping it with a loud, actionable warning
// fails honest instead. Other providers are unaffected, so exercising cloud/configured
// providers still works daemon-down. The reachability probe is injected for testing.
func pruneUnreachableBundledChat(providers []llm.Provider, reachable func() bool) []llm.Provider {
	out := make([]llm.Provider, 0, len(providers))
	for _, p := range providers {
		if p.Name == llm.SidecarChatProviderName && !reachable() {
			log.Warn().Str("provider", p.Name).
				Msg("benchmark: bundled chat host is not reachable on its sidecar port, skipping it (start the daemon to benchmark the bundled local model)")
			continue
		}
		out = append(out, p)
	}
	return out
}

// bundledChatSidecarReachable reports whether something is serving the bundled chat
// sidecar health endpoint. Any HTTP response (200 healthy, 503 still loading) means a
// sidecar is listening; only a transport error means nothing is there to benchmark.
func bundledChatSidecarReachable(ctx context.Context) bool {
	port := llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, llm.SidecarHealthURL(port), nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}
