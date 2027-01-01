package mail

import (
	"context"
	"strings"
	"testing"
)

func TestDefaultConfig_FillsProtocolDefaults(t *testing.T) {
	cfg := DefaultConfig(Config{})
	if cfg.SMTPPort != DefaultSMTPPort {
		t.Fatalf("SMTPPort = %d, want %d", cfg.SMTPPort, DefaultSMTPPort)
	}
	if cfg.IMAPPort != DefaultIMAPPort {
		t.Fatalf("IMAPPort = %d, want %d", cfg.IMAPPort, DefaultIMAPPort)
	}
	if cfg.POP3Port != DefaultPOP3Port {
		t.Fatalf("POP3Port = %d, want %d", cfg.POP3Port, DefaultPOP3Port)
	}
	if cfg.IMAPSecurity != SecurityAuto || cfg.POP3Security != SecurityAuto {
		t.Fatalf("security defaults = %q/%q, want auto/auto", cfg.IMAPSecurity, cfg.POP3Security)
	}
	if cfg.DenyOnEmpty {
		t.Fatalf("DenyOnEmpty should not be forced for an empty mail sender allowlist")
	}
}

// The dialer and the STARTTLS upgrade both follow one resolver. In auto mode a
// remote SMTP submission port (587) must connect plain and upgrade: dialing TLS
// there broke every send on loyd with "first record does not look like a TLS
// handshake". A loopback bridge stays plain, and explicit modes always win.
func TestResolveMailTransport(t *testing.T) {
	tests := []struct {
		name     string
		host     string
		port     int
		security string
		want     mailTransport
	}{
		{name: "remote imap default uses implicit tls", host: "imap.example.com", port: DefaultIMAPPort, want: transportImplicitTLS},
		{name: "remote smtps port uses implicit tls", host: "smtp.example.com", port: smtpImplicitTLSPort, want: transportImplicitTLS},
		{name: "remote smtp submission port upgrades with starttls", host: "smtp.example.com", port: DefaultSMTPPort, want: transportStartTLS},
		{name: "remote imap 143 upgrades with starttls", host: "imap.example.com", port: imapStartTLSPort, want: transportStartTLS},
		{name: "local bridge imap port uses plain socket in auto mode", host: "127.0.0.1", port: 1143, want: transportPlain},
		{name: "localhost pop3 bridge port uses plain socket in auto mode", host: "localhost", port: 1110, want: transportPlain},
		{name: "explicit tls overrides local endpoint", host: "127.0.0.1", port: 1143, security: SecurityTLS, want: transportImplicitTLS},
		{name: "explicit plain overrides remote default port", host: "imap.example.com", port: DefaultIMAPPort, security: SecurityPlain, want: transportPlain},
		{name: "explicit starttls on a local bridge", host: "127.0.0.1", port: 1143, security: SecurityStartTLS, want: transportStartTLS},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveMailTransport(tt.host, tt.port, tt.security)
			if err != nil {
				t.Fatalf("resolveMailTransport: %v", err)
			}
			if got != tt.want {
				t.Fatalf("transport = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResolveMailTransport_RejectsUnknownMode(t *testing.T) {
	if _, err := resolveMailTransport("smtp.example.com", DefaultSMTPPort, "ssl3"); err == nil {
		t.Fatal("an unknown security mode must fail, not fall back to a transport")
	}
}

func TestService_BufferRoundTrip(t *testing.T) {
	svc := NewService(Config{})
	svc.PushMessage(InboundMessage{ID: "m1", From: "alice@example.com", Body: "hello"})
	msg, err := svc.Recv(context.Background())
	if err != nil {
		t.Fatalf("Recv: %v", err)
	}
	if msg == nil || msg.ID != "m1" || msg.Body != "hello" {
		t.Fatalf("message = %#v", msg)
	}
}

func TestParseRawMessage(t *testing.T) {
	from, subject, body, attachments := parseRawMessage("From: alice@example.com\nSubject: Hi\n\nBody text")
	if from != "alice@example.com" || subject != "Hi" || body != "Body text" {
		t.Fatalf("parsed = %q %q %q", from, subject, body)
	}
	if len(attachments) != 0 {
		t.Fatalf("a plain message reports attachments: %#v", attachments)
	}
}

func TestBuildXOAuth2Token(t *testing.T) {
	token := BuildXOAuth2Token("user@example.com", "secret")
	if token == "" || strings.Contains(token, "secret") {
		t.Fatalf("unexpected xoauth2 token %q", token)
	}
}

func TestSenderAllowlist(t *testing.T) {
	svc := NewService(Config{AllowedSenders: []string{"alice@example.com"}})
	if !svc.isSenderAllowed("ALICE@example.com") {
		t.Fatalf("expected case-insensitive sender allow")
	}
	if !svc.isSenderAllowed("Alice Example <alice@example.com>") {
		t.Fatalf("expected display-name sender allow")
	}
	if svc.isSenderAllowed("bob@example.com") {
		t.Fatalf("expected non-allowlisted sender deny")
	}
}

func TestSenderAllowlist_EmptyAllowsMailboxMail(t *testing.T) {
	svc := NewService(Config{})
	if !svc.isSenderAllowed("anyone@example.com") {
		t.Fatalf("empty mail sender allowlist should accept mailbox-delivered mail")
	}
}

func TestIMAPSearchCriteria(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"", "UNSEEN"},
		{"unseen", "UNSEEN"},
		{"all", "ALL"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := imapSearchCriteria(tt.input)
			if err != nil {
				t.Fatalf("imapSearchCriteria: %v", err)
			}
			if got != tt.want {
				t.Fatalf("criteria = %q, want %q", got, tt.want)
			}
		})
	}
	if _, err := imapSearchCriteria("recent"); err == nil {
		t.Fatalf("unsupported criteria should fail")
	}
}

func TestIMAPScannerSupportsLargeSearchResponses(t *testing.T) {
	if MaxIMAPLineBytes < MaxBodyBytes {
		t.Fatalf("IMAP scanner line budget must support large mailbox SEARCH responses")
	}
}

func TestSubjectMatches(t *testing.T) {
	if !subjectMatches("Roboticus Test", "roboticus") {
		t.Fatalf("expected case-insensitive subject match")
	}
	if subjectMatches("Other", "roboticus") {
		t.Fatalf("expected non-matching subject to be skipped")
	}
}
