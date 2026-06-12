package mail

import (
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"
)

func dialMailTransport(host string, port int, security string) (net.Conn, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	useTLS, err := implicitTLSEnabledForEndpoint(host, port, security)
	if err != nil {
		return nil, err
	}
	if useTLS {
		return tls.Dial("tcp", addr, &tls.Config{ServerName: host})
	}
	return net.Dial("tcp", addr)
}

func implicitTLSEnabledForEndpoint(host string, port int, security string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(security)) {
	case "", SecurityAuto:
		if port == DefaultIMAPPort || port == DefaultPOP3Port {
			return true, nil
		}
		return !isLocalMailHost(host), nil
	case SecurityTLS:
		return true, nil
	case SecurityPlain, SecurityStartTLS:
		// STARTTLS connects plain and upgrades in-protocol (see wantsStartTLS).
		return false, nil
	default:
		return false, fmt.Errorf("unsupported mail security mode %q", security)
	}
}

// wantsStartTLS reports whether the endpoint should be upgraded to TLS in-protocol
// after a plain connect (the STARTTLS command), as opposed to implicit TLS at
// connect time. Used by the IMAP and SMTP clients to drive the upgrade.
func wantsStartTLS(security string) bool {
	return strings.EqualFold(strings.TrimSpace(security), SecurityStartTLS)
}

// mailTLSConfig builds the TLS configuration for a mail endpoint. A loopback host
// (a local bridge such as Proton Bridge on 127.0.0.1) presents a self-signed
// certificate and cannot be MITM'd over the network, so its cert is not
// chain-verified; every remote host is fully verified.
func mailTLSConfig(host string) *tls.Config {
	return &tls.Config{
		ServerName:         host,
		InsecureSkipVerify: isLocalMailHost(host), //nolint:gosec // loopback-only: self-signed local bridge cert, no network exposure
	}
}

func isLocalMailHost(host string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(host))
	if trimmed == "localhost" {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}
