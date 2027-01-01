package llm

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
	"net"
	"net/url"
	"os"
	"time"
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

	provider, _ := splitModelSpec(primary)
	pcfg, ok := cfg.Providers[provider]

	// The sidecar is identified by its endpoint, not its name (KOP-418): vince and arnold declare it
	// as [providers.local-qwen]. This preflight runs before the daemon starts the sidecar, so an
	// endpoint probe of it always fails at boot; the check that can fail for real is the GGUF.
	if RouteServedByChatSidecar(cfg, primary) {
		spec, enabled := EffectiveChatHost(cfg)
		if enabled && spec.IsConfigured() && !artifactExists(BundledGGUFPath(cfg, spec)) {
			return []string{fmt.Sprintf(
				"primary %q resolves to a bundled model whose GGUF artifact is missing at %s; "+
					"every turn will silently fall through to a fallback provider",
				primary, BundledGGUFPath(cfg, spec))}
		}
		// With the host disabled no sidecar starts, so a DECLARED provider on that port is the
		// operator's own server: fall through and probe it like any local endpoint.
		if enabled || !ok {
			return nil
		}
	}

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

// ArtifactExistsOnDisk is the default artifact probe. It follows symlinks and rejects a directory,
// so a DANGLING symlink named like a model reports absent rather than present -- which is not
// hypothetical: a dev instance on the box this was written on carries two .gguf symlinks pointing
// at models that no longer exist, and `ls` shows them exactly like real ones.
func ArtifactExistsOnDisk(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// LocalEndpointReachable reports whether a TCP connection to the provider URL's host:port succeeds
// within a short bound -- a cheap "is anything listening" probe, deliberately not an HTTP
// round-trip (a listening-but-wrong-endpoint server still beats a dead port, and the goal is
// catching the dead-port case).
func LocalEndpointReachable(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(u.Hostname(), port), preflightDialTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// preflightDialTimeout bounds the liveness probe. Short: this runs at boot and before a soak, and
// a slow answer is the same as no answer for the question being asked.
const preflightDialTimeout = 2 * time.Second
