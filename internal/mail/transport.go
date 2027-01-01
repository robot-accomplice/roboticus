package mail

import (
	"context"
	"crypto/tls"
	"fmt"
	"roboticus/internal/netguard"
	"net"
	"strconv"
	"strings"
	"time"
)

// mailDialTimeout bounds the TCP/TLS connect to a mail server, and mailIOTimeout bounds each
// individual read/write once connected. They exist because a mail server that accepts a
// connection and then says nothing is indistinguishable from a healthy slow one — without a
// deadline the read blocks forever.
//
// WHY that is severe here: SMTP Send runs inside the SHARED DeliveryWorker, so one stalled mail
// server wedged outbound delivery for EVERY channel, and the blocked goroutine outlived
// shutdown. These are per-operation bounds, not a total budget: a large message legitimately
// takes many writes, and each one earns a fresh deadline.
const (
	mailDialTimeout = 30 * time.Second
	mailIOTimeout   = 60 * time.Second
)

// dialMailTransport connects with TLS only for transportImplicitTLS. Plain and
// STARTTLS both connect on a plain socket; the caller drives the STARTTLS upgrade.
// Both TLS paths use mailTLSConfig, so a loopback bridge is handled the same way.
func dialMailTransport(ctx context.Context, host string, port int, transport mailTransport) (net.Conn, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialCtx, cancel := context.WithTimeout(ctx, mailDialTimeout)
	defer cancel()

	var d net.Dialer
	raw, err := d.DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	guarded := guardMailConn(ctx, raw)
	if transport != transportImplicitTLS {
		return guarded, nil
	}
	// TLS goes over the guarded socket, not under it. net/smtp sends a password only on a
	// connection it knows is TLS, and it knows that only from the type *tls.Conn. A wrapper
	// around the TLS connection hid it, and every authenticated send on port 465 failed with
	// "auth: unencrypted connection". The STARTTLS path already layers TLS this way.
	conn := tls.Client(guarded, mailTLSConfig(host))
	if err := conn.HandshakeContext(dialCtx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// guardMailConn makes a mail connection answer to ctx.
//
// Two protections, because they cover different failures. The per-op deadlines (mailConn) bound a
// server that stops responding mid-protocol. The close-on-cancel bounds OUR side: cancelling ctx
// (daemon shutdown, a caller giving up) closes the socket, which unblocks any in-flight
// scanner.Scan() immediately instead of orphaning the goroutine until the server relents. A
// deadline alone cannot do that — the goroutine would still sit there until it expires.
func guardMailConn(ctx context.Context, conn net.Conn) net.Conn {
	c := &mailConn{Conn: conn}
	c.stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	return c
}

// mailConn refreshes the I/O deadline on every read and write, so a stall anywhere in the
// protocol conversation is bounded rather than only the first operation after dialing.
type mailConn struct {
	net.Conn
	stop func() bool
}

func (c *mailConn) Read(b []byte) (int, error) {
	_ = c.SetReadDeadline(time.Now().Add(mailIOTimeout))
	return c.Conn.Read(b)
}

func (c *mailConn) Write(b []byte) (int, error) {
	_ = c.SetWriteDeadline(time.Now().Add(mailIOTimeout))
	return c.Conn.Write(b)
}

// Close releases the ctx watcher so a long-lived ctx cannot retain closed connections.
func (c *mailConn) Close() error {
	if c.stop != nil {
		c.stop()
	}
	return c.Conn.Close()
}

// mailTransport is how a mail connection is secured. One resolver decides it, so
// the dialer and the in-protocol STARTTLS upgrade can never disagree.
type mailTransport int

const (
	transportPlain       mailTransport = iota // plain socket, no upgrade
	transportImplicitTLS                      // TLS at connect time
	transportStartTLS                         // plain connect, then the STARTTLS command
)

func (t mailTransport) String() string {
	switch t {
	case transportImplicitTLS:
		return SecurityTLS
	case transportStartTLS:
		return SecurityStartTLS
	default:
		return SecurityPlain
	}
}

// Well-known ports whose security is fixed by convention.
const (
	smtpImplicitTLSPort = 465 // SMTPS
	imapStartTLSPort    = 143 // IMAP, upgraded in-protocol
)

// resolveMailTransport maps a configured security mode to a transport. In auto
// mode the port decides for remote hosts: the implicit-TLS ports dial TLS, the
// STARTTLS ports (SMTP submission 587, IMAP 143) connect plain and upgrade, and
// a loopback host (a local bridge) stays plain. Before this, auto dialed TLS on
// 587, and a STARTTLS server answered "first record does not look like a TLS
// handshake", so no mail went out.
func resolveMailTransport(host string, port int, security string) (mailTransport, error) {
	switch strings.ToLower(strings.TrimSpace(security)) {
	case "", SecurityAuto:
		return resolveAutoTransport(host, port), nil
	case SecurityTLS:
		return transportImplicitTLS, nil
	case SecurityStartTLS:
		return transportStartTLS, nil
	case SecurityPlain:
		return transportPlain, nil
	default:
		return transportPlain, fmt.Errorf("unsupported mail security mode %q", security)
	}
}

func resolveAutoTransport(host string, port int) mailTransport {
	switch {
	case port == DefaultIMAPPort || port == DefaultPOP3Port || port == smtpImplicitTLSPort:
		return transportImplicitTLS
	case netguard.IsLoopbackHost(host):
		return transportPlain
	case port == DefaultSMTPPort || port == imapStartTLSPort:
		return transportStartTLS
	default:
		return transportImplicitTLS
	}
}

// mailTLSConfig builds the TLS configuration for a mail endpoint. A loopback host
// (a local bridge such as Proton Bridge on 127.0.0.1) presents a self-signed
// certificate and cannot be MITM'd over the network, so its cert is not
// chain-verified; every remote host is fully verified.
func mailTLSConfig(host string) *tls.Config {
	return &tls.Config{
		ServerName:         host,
		InsecureSkipVerify: netguard.IsLoopbackHost(host), // loopback-only: self-signed local bridge cert, no network exposure
	}
}
