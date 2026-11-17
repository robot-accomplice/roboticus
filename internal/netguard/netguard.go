// Package netguard is the shared outbound-egress guard for requests to URLs a third
// party can influence — MCP OAuth discovery/registration/token endpoints, remote web
// fetch/search, and the like. It refuses connections to private, reserved, loopback,
// link-local, or cloud-metadata addresses, validated at DIAL time (so a hostname that
// resolves to an internal IP is blocked, defeating DNS-rebind) and on every redirect
// hop (so a public URL cannot redirect onto an internal address). This is the SSRF
// control http_fetch/web_search already enforce, factored into one place so new
// outbound surfaces reuse it instead of re-deriving the block-list.
package netguard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// Resolver resolves a host to IP addresses. *net.Resolver satisfies it; tests inject a
// deterministic stub so a unit test never depends on live DNS.
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// DefaultResolver is used when a caller passes nil; a package var so tests can inject a
// deterministic resolver.
var DefaultResolver Resolver = net.DefaultResolver

// lookupTimeout bounds the pre-dial DNS lookup so a slow or unreachable resolver fails
// fast (fail-closed) instead of hanging the system default resolver timeout.
const lookupTimeout = 5 * time.Second

// GuardedHTTPClient returns an *http.Client that refuses to connect to a private,
// reserved, loopback, link-local, or cloud-metadata address — validated at dial time
// and on every redirect hop. Use it for any request whose destination a third party can
// influence. TLS still verifies against the request hostname (the guard dials the
// validated IP but the transport's SNI/cert check uses the original host).
func GuardedHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ip, err := PublicIPForHost(ctx, DefaultResolver, host)
			if err != nil {
				return nil, fmt.Errorf("egress blocked: %w", err)
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			// A redirect Location is attacker-influenced; re-validate its host before
			// following (belt-and-suspenders with the dial guard).
			if _, err := PublicIPForHost(req.Context(), DefaultResolver, req.URL.Hostname()); err != nil {
				return fmt.Errorf("redirect egress blocked: %w", err)
			}
			return nil
		},
	}
}

// PublicIPForHost resolves host and returns a usable public IP, or an error if the host
// is empty, a literal private/reserved address, unresolvable, or resolves to a blocked
// address. Fail-closed: any resolution error blocks.
func PublicIPForHost(ctx context.Context, resolver Resolver, host string) (net.IP, error) {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "" {
		return nil, fmt.Errorf("URL has no host")
	}
	if IsPrivateHostString(lower) {
		return nil, blocked(lower, "private_literal", nil)
	}
	if isMDNSName(lower) {
		return nil, blocked(lower, "mdns_name", nil)
	}
	if resolver == nil {
		resolver = DefaultResolver
	}
	lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	ips, err := resolver.LookupIPAddr(lookupCtx, lower)
	if err != nil {
		return nil, fmt.Errorf("resolving host: %w", err)
	}
	var selected net.IP
	for _, ipAddr := range ips {
		ip := ipAddr.IP
		if ip == nil {
			continue
		}
		if IsBlockedIP(ip) {
			return nil, blocked(lower, "resolves_to_blocked_ip", ip)
		}
		if selected == nil {
			selected = ip
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("host resolved to no usable IP addresses")
	}
	return selected, nil
}

// blocked records a refused egress attempt and returns the caller-facing error. The log is
// the only trail of an SSRF attempt the guard stopped, so it names the host, the rule that
// fired, and the resolved address when there is one.
func blocked(host, reason string, ip net.IP) error {
	ev := log.Warn().Str("event", "egress_blocked").Str("host", host).Str("reason", reason)
	if ip != nil {
		ev = ev.Str("ip", ip.String())
	}
	ev.Msg("outbound request to an internal address refused")
	return fmt.Errorf("connecting to private or reserved addresses is not allowed")
}

// isMDNSName reports whether host is a multicast-DNS name (RFC 6762 ".local"). Such names
// resolve only on the local link, so they always name an internal device; the system
// resolver may answer them with any address, including one IsBlockedIP would pass.
func isMDNSName(host string) bool {
	host = strings.TrimSuffix(host, ".")
	return host == "local" || strings.HasSuffix(host, ".local")
}

// IsBlockedIP reports whether ip is loopback, private, link-local, unspecified,
// multicast, or the cloud-metadata address (169.254.169.254).
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() ||
		ip.IsMulticast() ||
		ip.Equal(net.ParseIP("169.254.169.254"))
}

// IsPrivateHostString is a string-based check for literal private/reserved hosts, used
// before (and as a fallback for) DNS resolution.
func IsPrivateHostString(host string) bool {
	if host == "127.0.0.1" || host == "::1" || host == "0.0.0.0" || host == "localhost" {
		return true
	}
	if strings.HasPrefix(host, "10.") || strings.HasPrefix(host, "192.168.") || strings.HasPrefix(host, "169.254.") {
		return true
	}
	if strings.HasPrefix(host, "172.") {
		parts := strings.SplitN(host, ".", 3)
		if len(parts) >= 2 {
			if second, err := strconv.Atoi(parts[1]); err == nil && second >= 16 && second <= 31 {
				return true
			}
		}
	}
	if strings.HasPrefix(host, "::ffff:") || strings.HasPrefix(host, "fe80:") {
		return true
	}
	return false
}
