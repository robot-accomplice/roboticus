package httpx

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"roboticus/internal/netguard"
)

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
			ip, err := netguard.PublicIPForHost(ctx, netguard.DefaultResolver, host)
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
			if _, err := netguard.PublicIPForHost(req.Context(), netguard.DefaultResolver, req.URL.Hostname()); err != nil {
				return fmt.Errorf("redirect egress blocked: %w", err)
			}
			return nil
		},
	}
}
