package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// authTLSSMTP is an SMTP server that speaks TLS from the first byte (SMTPS, port 465) and
// requires AUTH PLAIN before it accepts mail, as Gmail and most providers do on 465.
type authTLSSMTP struct {
	port   int
	mu     sync.Mutex
	authed bool
	got    int
}

func newAuthTLSSMTP(t *testing.T) *authTLSSMTP {
	t.Helper()
	certSrv := httptest.NewUnstartedServer(nil)
	certSrv.StartTLS() // only for its self-signed certificate
	certs := certSrv.TLS.Certificates
	certSrv.Close()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: certs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	f := &authTLSSMTP{port: ln.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *authTLSSMTP) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
	say("220 smtps ready")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		f.mu.Lock()
		authed := f.authed
		f.mu.Unlock()
		switch {
		case strings.HasPrefix(cmd, "EHLO"):
			say("250-smtps")
			say("250 AUTH PLAIN")
		case strings.HasPrefix(cmd, "AUTH PLAIN"):
			f.mu.Lock()
			f.authed = true
			f.mu.Unlock()
			say("235 accepted")
		case strings.HasPrefix(cmd, "MAIL FROM:") && !authed:
			say("530 authentication required")
		case strings.HasPrefix(cmd, "DATA"):
			say("354 go ahead")
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
			}
			f.mu.Lock()
			f.got++
			f.mu.Unlock()
			say("250 queued")
		case strings.HasPrefix(cmd, "QUIT"):
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

// An authenticated send over implicit TLS (port 465) must reach the server. net/smtp sends a
// password only when it knows the connection is TLS, and it learns that from the connection's
// type. The deadline and cancel wrapper once hid the TLS connection, so every authenticated
// send on 465 failed with "auth: unencrypted connection" and no mail went out.
func TestSend_ImplicitTLSWithAuthDeliversTheMessage(t *testing.T) {
	f := newAuthTLSSMTP(t)
	svc := NewService(Config{
		FromAddress: "agent@example.com", Username: "agent@example.com", Password: "app-password",
		// net/smtp lets AUTH through without TLS for the exact names localhost, 127.0.0.1 and ::1.
		// The IPv4-mapped form reaches the same loopback listener without that exemption, so
		// the test sees what a remote server such as smtp.gmail.com sees.
		SMTPHost: "::ffff:127.0.0.1", SMTPPort: f.port, SMTPSecurity: SecurityTLS,
	})
	if err := svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "hello"}); err != nil {
		t.Fatalf("send over implicit TLS with auth failed: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.authed || f.got != 1 {
		t.Fatalf("authed=%v messages=%d, want an authenticated delivery of 1 message", f.authed, f.got)
	}
}
