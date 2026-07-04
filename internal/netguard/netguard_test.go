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
	for _, h := range []string{"127.0.0.1", "localhost", "10.0.0.1", "192.168.1.1", "169.254.169.254", "172.16.0.1", "172.31.255.1", "::1", "fe80::1"} {
		if !IsPrivateHostString(h) {
			t.Errorf("%q should be private/reserved", h)
		}
	}
	for _, h := range []string{"example.com", "8.8.8.8", "172.32.0.1", "notion.so"} {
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
	// Literal private host is blocked before resolution.
	if _, err := PublicIPForHost(context.Background(), res, "127.0.0.1"); err == nil {
		t.Error("literal loopback must be blocked")
	}
}
