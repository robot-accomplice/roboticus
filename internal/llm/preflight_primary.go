package llm

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// PreflightPrimaryModel checks, at startup, that the configured primary route is
// actually usable — and returns human-readable problems (empty slice = healthy).
// It catches the two silent primary failures the operator hit in prod, both of
// which degrade every turn while looking fine at a glance:
//
//   - a primary naming a BUNDLED model whose GGUF artifact is absent from disk
//     (e.g. models.primary = gemma-4-12b with no such file): the route silently
//     falls through to a cloud fallback on every turn.
//   - a primary naming a LOCAL endpoint provider that is not listening (e.g. an
//     mlx server at a dead port): every turn stalls to the per-provider timeout
//     before falling back.
//
// The two I/O probes are injected so the check is pure and testable; production
// wires os.Stat and a live endpoint probe. Cloud-provider reachability is left to
// the circuit breaker — a boot probe there would add a network dependency to
// startup and duplicate the breaker's job — so only local providers are probed.
// The result is advisory: callers log it loudly (no-silent-failures) and boot
// continues on fallbacks rather than refusing to start.
func PreflightPrimaryModel(cfg *core.Config, artifactExists func(path string) bool, endpointReachable func(url string) bool) []string {
	if cfg == nil {
		return nil
	}
	primary := strings.TrimSpace(cfg.Models.Primary)
	if primary == "" {
		return []string{"models.primary is empty; every turn falls through to fallback providers"}
	}

	if IsBundledChatRoute(primary) {
		spec, enabled := EffectiveChatHost(cfg)
		if enabled && spec.IsConfigured() && !artifactExists(BundledGGUFPath(cfg, spec)) {
			return []string{fmt.Sprintf(
				"primary %q resolves to a bundled model whose GGUF artifact is missing at %s; "+
					"every turn will silently fall through to a fallback provider",
				primary, BundledGGUFPath(cfg, spec))}
		}
		return nil
	}

	provider, _ := splitModelSpec(primary)
	pcfg, ok := cfg.Providers[provider]
	if !ok {
		return []string{fmt.Sprintf(
			"primary %q names provider %q which is not configured; "+
				"every turn will silently fall through to a fallback provider", primary, provider)}
	}
	if pcfg.IsLocal && strings.TrimSpace(pcfg.URL) != "" && !endpointReachable(pcfg.URL) {
		return []string{fmt.Sprintf(
			"primary %q local provider %q endpoint %s is not reachable; "+
				"every turn will stall until the per-provider timeout before falling back",
			primary, provider, pcfg.URL)}
	}
	return nil
}
