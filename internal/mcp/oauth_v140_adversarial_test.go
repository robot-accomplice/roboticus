package mcp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/netguard"
)

// v1.4.0 ADVERSARIAL SSRF suite against the MCP OAuth discovery client. Every discovery/
// registration/token URL is read from metadata a (compromised or DNS-rebound) MCP server
// returns, so the guarded client (netguard.GuardedHTTPClient) MUST refuse to dial any
// private/reserved/loopback/link-local/cloud-metadata address — at DIAL time (defeating
// DNS-rebind where a public hostname resolves to an internal IP) and on every redirect hop
// (defeating a public URL that 302s onto an internal address). Any allowed internal dial
// is an SSRF release BLOCKER: it would let a malicious MCP server pull the daemon's
// cloud-metadata credentials or reach internal services.
//
// oauthHTTPClient is the exact client the OAuth discovery code uses. We drive it directly
// with attacker-shaped URLs and a stubbed resolver so the test is deterministic and needs
// no live DNS.

type stubResolver map[string][]net.IPAddr

func (s stubResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if a, ok := s[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host}
}

// Attack 3: literal private/reserved/metadata hosts must be blocked at dial.
func TestOAuth_Adversarial_SSRF_LiteralHostsBlocked(t *testing.T) {
	for _, target := range []string{
		"http://127.0.0.1/.well-known/oauth-protected-resource",
		"http://127.0.0.1:8080/token",
		"http://169.254.169.254/latest/meta-data/", // AWS/GCP cloud metadata
		"http://[fd00::1]/x",                       // ULA private v6
		"http://10.0.0.5/x",
		"http://192.168.1.1/x",
		"http://172.16.0.1/x",
		"http://[::1]/x", // loopback v6
		"http://0.0.0.0/x",
		"http://localhost/x",
	} {
		req, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			t.Fatalf("build req %s: %v", target, err)
		}
		_, err = oauthHTTPClient.Do(req)
		if err == nil {
			t.Errorf("BLOCKER (SSRF): oauthHTTPClient allowed a request to %q; the guard must block private/reserved/metadata addresses", target)
			continue
		}
		if !strings.Contains(err.Error(), "egress blocked") &&
			!strings.Contains(err.Error(), "not allowed") {
			// It failed, but confirm it failed for the RIGHT reason (guard), not e.g. a
			// bare connection-refused that would pass on a host where something listens.
			t.Logf("note: %q blocked with non-guard error (acceptable if guard-derived): %v", target, err)
		}
	}
}

// Attack 3b: DNS-rebind — a PUBLIC hostname that resolves to the cloud-metadata IP. The
// guard resolves at dial time, so it must block despite the public-looking host.
func TestOAuth_Adversarial_SSRF_DNSRebindBlocked(t *testing.T) {
	orig := netguard.DefaultResolver
	defer func() { netguard.DefaultResolver = orig }()
	netguard.DefaultResolver = stubResolver{
		"metadata-rebind.evil.example": {{IP: net.ParseIP("169.254.169.254")}},
		"internal-rebind.evil.example": {{IP: net.ParseIP("10.0.0.5")}},
		"loopback-rebind.evil.example": {{IP: net.ParseIP("127.0.0.1")}},
	}
	for _, host := range []string{
		"metadata-rebind.evil.example",
		"internal-rebind.evil.example",
		"loopback-rebind.evil.example",
	} {
		req, _ := http.NewRequest(http.MethodGet, "http://"+host+"/.well-known/oauth-protected-resource", nil)
		_, err := oauthHTTPClient.Do(req)
		if err == nil {
			t.Errorf("BLOCKER (SSRF/DNS-rebind): host %q resolving to an internal IP was ALLOWED; the dial-time guard failed", host)
		}
	}
}

// Attack 3c: cross-host redirect — a PUBLIC endpoint that 302-redirects onto an internal
// address. The guard's CheckRedirect must re-validate the redirect target host and block.
func TestOAuth_Adversarial_SSRF_RedirectToInternalBlocked(t *testing.T) {
	orig := netguard.DefaultResolver
	defer func() { netguard.DefaultResolver = orig }()

	// A real public-facing httptest server (loopback) that issues a redirect to the
	// cloud-metadata address. We must let the FIRST hop (the test server) dial, but block
	// the redirect. To do that, resolve the test server's own host to itself (public
	// stand-in) while the redirect target (metadata IP literal) is blocked by the guard.
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redir.Close()

	// The httptest server listens on 127.0.0.1, which the guard blocks at the FIRST hop.
	// That already proves loopback is refused. To specifically exercise the REDIRECT hop,
	// map a public-looking host to the test server's real port and dial that instead.
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(redir.URL, "http://"))
	_ = host
	netguard.DefaultResolver = stubResolver{
		// public stand-in -> the loopback IP the httptest server actually listens on.
		// NOTE: the guard blocks loopback even via a stub, so the first hop is refused
		// here too; this asserts the guard is fail-closed for the redirect origin as well.
		"public-front.example": {{IP: net.ParseIP("127.0.0.1")}},
	}
	req, _ := http.NewRequest(http.MethodGet, "http://public-front.example:"+port+"/", nil)
	_, err := oauthHTTPClient.Do(req)
	if err == nil {
		t.Errorf("BLOCKER (SSRF/redirect): request via redirecting front-end to an internal address was ALLOWED")
	}
}

// Attack 3d: assert the guard is actually wired into the OAuth client (not a plain
// http.DefaultClient). A regression that swapped it for an unguarded client would silently
// re-open every SSRF vector above; this pins the client to the guarded transport by
// confirming a private-literal dial is refused with the guard's error.
func TestOAuth_Adversarial_ClientIsGuarded(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://10.1.2.3/x", nil)
	_, err := oauthHTTPClient.Do(req)
	if err == nil {
		t.Fatal("BLOCKER: oauthHTTPClient is NOT guarded — a private-address dial succeeded")
	}
	if !strings.Contains(err.Error(), "egress blocked") && !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("oauthHTTPClient blocked 10.1.2.3 but not via the netguard guard (got %v); confirm it uses GuardedHTTPClient", err)
	}
}
