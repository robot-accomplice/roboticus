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
	case SecurityPlain:
		return false, nil
	default:
		return false, fmt.Errorf("unsupported mail security mode %q", security)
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
