package daemon

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"time"

	"roboticus/internal/llm"
)

// preflightPrimaryModel checks, at startup, that the configured primary route is
// actually usable and surfaces any problem LOUDLY on stderr — which, unlike the
// zerolog logger, is not suppressed during boot, so the operator sees it at
// startup rather than discovering it as silently-degraded turns. It caught two
// real prod failures: a primary naming a bundled GGUF absent from disk (falls
// through to cloud every turn) and a primary naming a local endpoint that is not
// listening (stalls every turn to the per-provider timeout). Advisory by design:
// boot continues on fallbacks rather than refusing to start.
func (b *daemonBuilder) preflightPrimaryModel() {
	for _, w := range llm.PreflightPrimaryModel(b.cfg, artifactExistsOnDisk, localEndpointReachable) {
		fmt.Fprintf(os.Stderr, "\n⚠️  PRIMARY PREFLIGHT: %s\n", w)
	}
}

func artifactExistsOnDisk(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// localEndpointReachable reports whether a TCP connection to the provider URL's
// host:port succeeds within a short bound — a cheap "is anything listening"
// probe, deliberately not an HTTP round-trip (a listening-but-wrong-endpoint
// server still beats a dead port, and the goal is catching the dead-port case).
func localEndpointReachable(raw string) bool {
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
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(u.Hostname(), port), 2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
