// Package netguard is the shared outbound-egress guard for requests to URLs a third
// party can influence — MCP OAuth discovery/registration/token endpoints, remote web
// fetch/search, and the like. It imports no net/http, so packages in the db
// dependency cone can use its host checks; the dial-time HTTP client built on it
// lives in internal/httpx (GuardedHTTPClient). It refuses connections to private, reserved, loopback,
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

// metadataIP is the cloud instance-metadata address.
var metadataIP = net.ParseIP("169.254.169.254")

// BlockedIPReason names the class that makes ip internal, or returns "" when ip is public.
// It is the one list of internal address classes: IsBlockedIP refuses on it, and the
// browser's warn-only navigation check labels with it.
func BlockedIPReason(ip net.IP) string {
	switch {
	case ip == nil:
		return "no address"
	case ip.Equal(metadataIP):
		return "cloud metadata endpoint"
	case ip.IsLoopback():
		return "loopback address"
	case ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast():
		return "link-local address"
	case ip.IsPrivate():
		return "private (RFC1918/ULA) address"
	case ip.IsUnspecified():
		return "unspecified address"
	case ip.IsMulticast():
		return "multicast address"
	}
	return ""
}

// IsBlockedIP reports whether ip is loopback, private, link-local, unspecified,
// multicast, or the cloud-metadata address (169.254.169.254).
func IsBlockedIP(ip net.IP) bool {
	return BlockedIPReason(ip) != ""
}

// IsLoopbackHost reports whether host names this machine's loopback interface: the name
// "localhost" or a loopback IP literal. It does no DNS. Use it for a configured host name
// (a bind address, a mail server); a connection's peer address is checked as an IP only.
func IsLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsPrivateHostString reports whether host is, without DNS, a private or reserved host: the
// name "localhost" or an IP literal in a class IsBlockedIP refuses. Any other name is NOT
// private here; PublicIPForHost resolves it and checks every answer. It parses the IP rather
// than matching string prefixes, which refused real names such as "10.example.com".
func IsPrivateHostString(host string) bool {
	if IsLoopbackHost(host) {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && IsBlockedIP(ip)
}
