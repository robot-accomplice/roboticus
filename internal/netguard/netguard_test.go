package netguard

import (
	"context"
	"net"
	"testing"
)

type stubResolver map[string][]net.IPAddr

func (s stubResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if a, ok := s[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host}
}

func TestIsPrivateHostString(t *testing.T) {
	for _, h := range []string{"127.0.0.1", "localhost", "10.0.0.1", "192.168.1.1", "169.254.169.254", "172.16.0.1", "172.31.255.1", "::1", "fe80::1", "::ffff:127.0.0.1", "0.0.0.0", "LOCALHOST", "fd00::1", "224.0.0.1", "::"} {
		if !IsPrivateHostString(h) {
			t.Errorf("%q should be private/reserved", h)
		}
	}
	// Names that only LOOK like private prefixes are real hostnames: the old prefix match refused
	// them before DNS ever ran. They now resolve, and PublicIPForHost checks the answers.
	for _, h := range []string{"example.com", "8.8.8.8", "172.15.0.1", "172.32.0.1", "notion.so", "10.example.com", "192.168.example.com", "fe80.example.com", "::ffff:8.8.8.8"} {
		if IsPrivateHostString(h) {
			t.Errorf("%q should NOT be flagged private", h)
		}
	}
}

func TestIsBlockedIP(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "192.168.0.1", "169.254.169.254", "::1", "0.0.0.0", "224.0.0.1"} {
		if !IsBlockedIP(net.ParseIP(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "93.184.216.34"} {
		if IsBlockedIP(net.ParseIP(s)) {
			t.Errorf("%s should NOT be blocked", s)
		}
	}
}

func TestPublicIPForHost(t *testing.T) {
	res := stubResolver{
		"public.example.com":  {{IP: net.ParseIP("93.184.216.34")}},
		"rebind.example.com":  {{IP: net.ParseIP("169.254.169.254")}}, // DNS-rebind to metadata
		"internal.corp.local": {{IP: net.ParseIP("10.0.0.5")}},
	}
	if ip, err := PublicIPForHost(context.Background(), res, "public.example.com"); err != nil || ip == nil {
		t.Errorf("public host must resolve: ip=%v err=%v", ip, err)
	}
	// A hostname that RESOLVES to an internal/metadata IP must be blocked (DNS-rebind).
	if _, err := PublicIPForHost(context.Background(), res, "rebind.example.com"); err == nil {
		t.Error("host resolving to the metadata IP must be blocked")
	}
	if _, err := PublicIPForHost(context.Background(), res, "internal.corp.local"); err == nil {
		t.Error("host resolving to a private IP must be blocked")
	}
	// One private answer among public ones blocks the host: the dialer could pick any of them.
	mixed := stubResolver{"mixed.example.com": {{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("127.0.0.1")}}}
	if _, err := PublicIPForHost(context.Background(), mixed, "mixed.example.com"); err == nil {
		t.Error("host with a private address among its answers must be blocked")
	}
	// Literal private host is blocked before resolution.
	if _, err := PublicIPForHost(context.Background(), res, "127.0.0.1"); err == nil {
		t.Error("literal loopback must be blocked")
	}
}

// mDNS (.local) names resolve on the LAN to devices the daemon can reach and a remote caller
// cannot: printers, NAS boxes, home routers. They must be refused by NAME, before resolution,
// because the system resolver may hand back any address -- including a public-looking one on a
// misconfigured network. The stub resolves them to a public IP to prove the name check fires.
func TestPublicIPForHost_BlocksMDNSNames(t *testing.T) {
	public := []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}
	res := stubResolver{"printer.local": public, "nas.local": public, "printer.local.": public}
	for _, h := range []string{"printer.local", "nas.LOCAL", "printer.local."} {
		if _, err := PublicIPForHost(context.Background(), res, h); err == nil {
			t.Errorf("mDNS host %q must be blocked", h)
		}
	}
	if _, err := PublicIPForHost(context.Background(), stubResolver{"local.example.com": public}, "local.example.com"); err != nil {
		t.Errorf("a public name that merely contains 'local' must resolve: %v", err)
	}
}

// IPv6 unique-local (fc00::/7), IPv6 link-local, and IPv4-mapped private addresses are internal
// destinations however they are spelled, as literals or as DNS answers.
func TestPublicIPForHost_BlocksIPv6InternalForms(t *testing.T) {
	internal := []string{"fd00::1", "fc00::1", "fdff:ffff::1", "fe80::1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "::ffff:127.0.0.1"}
	for _, lit := range internal {
		if _, err := PublicIPForHost(context.Background(), stubResolver{}, lit); err == nil {
			t.Errorf("literal %s must be blocked", lit)
		}
		res := stubResolver{"rebind.example.com": {{IP: net.ParseIP(lit)}}}
		if _, err := PublicIPForHost(context.Background(), res, "rebind.example.com"); err == nil {
			t.Errorf("host resolving to %s must be blocked", lit)
		}
	}
}

// TestIsLoopbackHost pins the configured-host loopback check that mail TLS and the posture audit
// share. It does no DNS: a name other than "localhost" is never loopback, however it resolves.
func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, " LocalHost ": true, "127.0.0.1": true, "127.8.9.10": true, "::1": true,
		"": false, "0.0.0.0": false, "::": false, "10.0.0.1": false, "imap.example.com": false,
		"localhost.example.com": false,
	} {
		if got := IsLoopbackHost(host); got != want {
			t.Errorf("IsLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

// TestBlockedIPReasonAgreesWithIsBlockedIP pins that the refusal and the browser's warning read
// one list: every blocked IP has a reason, and every public IP has none.
func TestBlockedIPReasonAgreesWithIsBlockedIP(t *testing.T) {
	for _, s := range []string{"169.254.169.254", "127.0.0.1", "10.1.2.3", "fe80::1", "0.0.0.0", "224.0.0.1", "fd00::1", "8.8.8.8", "2606:4700::1"} {
		ip := net.ParseIP(s)
		if (BlockedIPReason(ip) != "") != IsBlockedIP(ip) {
			t.Errorf("%s: reason %q disagrees with IsBlockedIP=%v", s, BlockedIPReason(ip), IsBlockedIP(ip))
		}
	}
	if got := BlockedIPReason(net.ParseIP("169.254.169.254")); got != "cloud metadata endpoint" {
		t.Errorf("metadata IP reason = %q, want the metadata label ahead of link-local", got)
	}
}
