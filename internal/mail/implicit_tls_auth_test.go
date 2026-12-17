package mail

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/textproto"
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
	// authReply is the answer to AUTH; empty means "235 accepted".
	authReply string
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
			reply := f.authReply
			f.authed = reply == ""
			f.mu.Unlock()
			if reply == "" {
				reply = "235 accepted"
			}
			say(reply)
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

func authTLSService(f *authTLSSMTP) *Service {
	return NewService(Config{
		FromAddress: "agent@example.com", Username: "agent@example.com", Password: "app-password",
		SMTPHost: "::ffff:127.0.0.1", SMTPPort: f.port, SMTPSecurity: SecurityTLS,
	})
}

// A 5xx answer to AUTH (a wrong password) fails the same way on every retry, so the send says so.
// A 4xx answer is temporary, and a retry can succeed, so it must stay retryable.
func TestSend_PermanentAuthReplyIsRefusedTemporaryIsNot(t *testing.T) {
	for reply, wantRefused := range map[string]bool{
		"535 5.7.8 bad credentials": true,
		"454 4.7.0 try again later": false,
	} {
		f := newAuthTLSSMTP(t)
		f.authReply = reply
		err := authTLSService(f).Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "hello"})
		if !errors.Is(err, ErrSendNotAccepted) {
			t.Fatalf("%s: err = %v, want ErrSendNotAccepted", reply, err)
		}
		if got := errors.Is(err, ErrSendRefused); got != wantRefused {
			t.Errorf("%s: refused = %v, want %v (err %v)", reply, got, wantRefused, err)
		}
	}
}

// The classifier decides whether a retry can help. A setting or a certificate fails the same way
// every time; a network failure or a busy server can pass on the next attempt.
func TestPermanentSendFailure_RetryOnlyWhatCanChange(t *testing.T) {
	cases := map[string]struct {
		err  error
		want bool
	}{
		"client will not send the password": {fmt.Errorf("auth: %w", clientAuthRefusal(errors.New("unencrypted connection"))), true},
		"unknown security mode":             {settingsFailure{errors.New(`unsupported mail security mode "x"`)}, true},
		"550 mailbox unavailable":           {fmt.Errorf("rcpt to: %w", &textproto.Error{Code: 550, Msg: "no such user"}), true},
		"untrusted certificate":             {fmt.Errorf("dial: %w", x509.UnknownAuthorityError{}), true},
		"TLS on a plain port":               {fmt.Errorf("dial: %w", tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), true},
		"421 service not available":         {fmt.Errorf("mail from: %w", &textproto.Error{Code: 421, Msg: "busy"}), false},
		"connection refused":                {fmt.Errorf("dial: %w", &net.OpError{Op: "dial", Err: errors.New("connection refused")}), false},
		"auth cut off by the network":       {fmt.Errorf("auth: %w", clientAuthRefusal(io.EOF)), false},
	}
	for name, c := range cases {
		if got := permanentSendFailure(c.err); got != c.want {
			t.Errorf("%s: permanent = %v, want %v", name, got, c.want)
		}
	}
}

// Plain mode with a login to a remote host is a settings error: net/smtp will not send the
// password without TLS ("auth: unencrypted connection", the error of the port 465 incident). It
// fails the same way every time, so the send reports it as refused and no retry follows.
func TestSend_ClientAuthRefusalIsRefused(t *testing.T) {
	f := newFakeSMTP(t, fakeAcceptAll)
	svc := NewService(Config{
		FromAddress: "agent@example.com", Username: "agent@example.com", Password: "app-password",
		SMTPHost: "::ffff:127.0.0.1", SMTPPort: f.port, SMTPSecurity: SecurityPlain,
	})
	err := svc.Send(context.Background(), OutboundMessage{To: "ops@example.com", Body: "hello"})
	if !errors.Is(err, ErrSendRefused) || !strings.Contains(err.Error(), "unencrypted connection") {
		t.Fatalf("err = %v, want ErrSendRefused for the client's auth refusal", err)
	}
	if f.received() != 0 {
		t.Fatal("a message went out without the login")
	}
}
