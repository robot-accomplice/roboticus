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
	if !cfg.DenyOnEmpty {
		t.Fatalf("DenyOnEmpty should default true without allowed senders")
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
	from, subject, body := parseRawMessage("From: alice@example.com\nSubject: Hi\n\nBody text")
	if from != "alice@example.com" || subject != "Hi" || body != "Body text" {
		t.Fatalf("parsed = %q %q %q", from, subject, body)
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
	if svc.isSenderAllowed("bob@example.com") {
		t.Fatalf("expected non-allowlisted sender deny")
	}
}
