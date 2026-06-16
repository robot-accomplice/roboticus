// Code organization: test file split by responsibility (~500-line cap).

package channel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// email.go -- smtpDomain, isSenderAllowed, PushMessage, Recv
// ---------------------------------------------------------------------------

func TestEmailSmtpDomain(t *testing.T) {
	e := NewEmailAdapter(EmailConfig{FromAddress: "bot@example.com"})
	if got := e.smtpDomain(); got != "example.com" {
		t.Errorf("smtpDomain = %q, want %q", got, "example.com")
	}

	e2 := NewEmailAdapter(EmailConfig{FromAddress: "noatsign", SMTPHost: "smtp.example.com"})
	if got := e2.smtpDomain(); got != "smtp.example.com" {
		t.Errorf("smtpDomain = %q, want %q", got, "smtp.example.com")
	}
}

func TestEmailIsSenderAllowed(t *testing.T) {
	e := NewEmailAdapter(EmailConfig{AllowedSenders: []string{"alice@example.com", "bob@example.com"}})
	if !e.isSenderAllowed("Alice@Example.com") {
		t.Error("should be case-insensitive match")
	}
	if e.isSenderAllowed("eve@evil.com") {
		t.Error("should reject unlisted sender")
	}

	e2 := NewEmailAdapter(EmailConfig{})
	if !e2.isSenderAllowed("anyone@anywhere.com") {
		t.Error("empty email sender allowlist should accept mailbox mail by default")
	}

	e3 := NewEmailAdapter(EmailConfig{DenyOnEmpty: true})
	if e3.isSenderAllowed("anyone@anywhere.com") {
		t.Error("explicit DenyOnEmpty should reject empty sender allowlist")
	}
}

func TestEmailPushAndRecv(t *testing.T) {
	e := NewEmailAdapter(EmailConfig{FromAddress: "bot@example.com"})
	ctx := context.Background()

	msg, _ := e.Recv(ctx)
	if msg != nil {
		t.Fatal("expected nil from empty buffer")
	}

	e.PushMessage(InboundMessage{ID: "1", Content: "hello"})
	msg, _ = e.Recv(ctx)
	if msg == nil || msg.Content != "hello" {
		t.Fatal("expected 'hello'")
	}

	msg, _ = e.Recv(ctx)
	if msg != nil {
		t.Fatal("expected nil after drain")
	}
}

func TestEmailStartIMAPPoller_NoHost(t *testing.T) {
	e := NewEmailAdapter(EmailConfig{})
	err := e.StartIMAPPoller(context.Background())
	if err != nil {
		t.Fatalf("no IMAP host should return nil: %v", err)
	}
}

// ---------------------------------------------------------------------------
// whatsapp.go -- NewWhatsAppAdapter, VerifyWebhook, ValidateWebhookSignature,
//   ProcessWebhook, isSenderAllowed, Send, Recv
// ---------------------------------------------------------------------------

func TestNewWhatsAppAdapter_Defaults(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{Token: "tok", PhoneNumberID: "123"})
	if a.PlatformName() != "whatsapp" {
		t.Fatalf("expected whatsapp, got %s", a.PlatformName())
	}
	if a.cfg.APIVersion != "v21.0" {
		t.Fatalf("expected v21.0, got %s", a.cfg.APIVersion)
	}
	if !a.cfg.DenyOnEmpty {
		t.Fatal("expected DenyOnEmpty=true when AllowedNumbers is empty")
	}
	url := a.apiURL("messages")
	if !strings.Contains(url, "v21.0") || !strings.Contains(url, "123") {
		t.Fatalf("apiURL = %s", url)
	}
}

func TestWhatsAppVerifyWebhook(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{VerifyToken: "my-token"})

	challenge, ok := a.VerifyWebhook("subscribe", "my-token", "challenge123")
	if !ok || challenge != "challenge123" {
		t.Fatal("should pass verification")
	}
	if _, ok := a.VerifyWebhook("subscribe", "wrong-token", "ch"); ok {
		t.Fatal("should fail with wrong token")
	}
	if _, ok := a.VerifyWebhook("not-subscribe", "my-token", "ch"); ok {
		t.Fatal("should fail with wrong mode")
	}
}

func TestWhatsAppValidateWebhookSignature(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{AppSecret: "secret123"})
	body := []byte(`{"test":"data"}`)
	mac := hmac.New(sha256.New, []byte("secret123"))
	mac.Write(body)
	validSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !a.ValidateWebhookSignature(body, validSig) {
		t.Fatal("valid signature should pass")
	}
	if a.ValidateWebhookSignature(body, "sha256=invalid") {
		t.Fatal("invalid signature should fail")
	}

	// v1.2.0 audit: no configured secret now FAILS CLOSED (was fail-open), unless
	// the explicit insecure dev opt-out is set.
	a2 := NewWhatsAppAdapter(WhatsAppConfig{})
	if a2.ValidateWebhookSignature(body, "anything") {
		t.Fatal("no secret must fail closed (reject), not accept unsigned webhooks")
	}
	a3 := NewWhatsAppAdapter(WhatsAppConfig{AllowUnsignedWebhooks: true})
	if !a3.ValidateWebhookSignature(body, "anything") {
		t.Fatal("explicit allow_unsigned_webhooks should accept (dev opt-out)")
	}
}

func TestWhatsAppProcessWebhook_AllTypes(t *testing.T) {
	tests := []struct {
		name    string
		allowed []string
		payload string
		wantNil bool
		wantID  string
		wantErr bool
	}{
		{
			name:    "text message",
			allowed: []string{"+15551234567"},
			payload: `{"entry":[{"changes":[{"value":{"messages":[{"id":"wamid.1","from":"+15551234567","timestamp":"1700000000","type":"text","text":{"body":"hello"}}]}}]}]}`,
			wantID:  "wamid.1",
		},
		{
			name:    "image message",
			allowed: []string{"+15551234567"},
			payload: `{"entry":[{"changes":[{"value":{"messages":[{"id":"wamid.2","from":"+15551234567","timestamp":"1700000000","type":"image","image":{"id":"img1","caption":"photo"}}]}}]}]}`,
			wantID:  "wamid.2",
		},
		{
			name:    "video message",
			allowed: []string{"+15551234567"},
			payload: `{"entry":[{"changes":[{"value":{"messages":[{"id":"wamid.3","from":"+15551234567","timestamp":"1700000000","type":"video","video":{"id":"vid1","caption":"clip"}}]}}]}]}`,
			wantID:  "wamid.3",
		},
		{
			name:    "audio message",
			allowed: []string{"+15551234567"},
			payload: `{"entry":[{"changes":[{"value":{"messages":[{"id":"wamid.4","from":"+15551234567","timestamp":"1700000000","type":"audio","audio":{"id":"aud1"}}]}}]}]}`,
			wantID:  "wamid.4",
		},
		{
			name:    "document message",
			allowed: []string{"+15551234567"},
			payload: `{"entry":[{"changes":[{"value":{"messages":[{"id":"wamid.5","from":"+15551234567","timestamp":"1700000000","type":"document","document":{"id":"doc1","filename":"report.pdf"}}]}}]}]}`,
			wantID:  "wamid.5",
		},
		{
			name:    "sender not allowed",
			allowed: []string{"+15551111111"},
			payload: `{"entry":[{"changes":[{"value":{"messages":[{"id":"wamid.6","from":"+15559999999","timestamp":"1700000000","type":"text","text":{"body":"hi"}}]}}]}]}`,
			wantNil: true,
		},
		{
			name:    "empty text ignored",
			allowed: []string{"+15551234567"},
			payload: `{"entry":[{"changes":[{"value":{"messages":[{"id":"wamid.7","from":"+15551234567","timestamp":"1700000000","type":"text","text":{"body":""}}]}}]}]}`,
			wantNil: true,
		},
		{
			name:    "no messages",
			allowed: []string{"+15551234567"},
			payload: `{"entry":[{"changes":[{"value":{"messages":[]}}]}]}`,
			wantNil: true,
		},
		{
			name:    "invalid JSON",
			allowed: []string{"+15551234567"},
			payload: `{invalid`,
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := NewWhatsAppAdapter(WhatsAppConfig{
				Token:          "tok",
				PhoneNumberID:  "123",
				AllowedNumbers: tt.allowed,
			})
			msg, err := a.ProcessWebhook([]byte(tt.payload))
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantNil {
				if msg != nil {
					t.Fatalf("expected nil, got %+v", msg)
				}
				return
			}
			if msg == nil {
				t.Fatal("expected message")
			}
			if msg.ID != tt.wantID {
				t.Fatalf("ID = %q, want %q", msg.ID, tt.wantID)
			}
			if msg.Platform != "whatsapp" {
				t.Fatalf("platform = %s", msg.Platform)
			}
			if got := msg.Metadata["is_group"]; got != false {
				t.Fatalf("is_group = %v, want false", got)
			}
			if got := msg.Metadata["sender_phone"]; got != msg.SenderID {
				t.Fatalf("sender_phone = %v, want %s", got, msg.SenderID)
			}
		})
	}
}

func TestWhatsAppRecv_Empty(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{Token: "tok", PhoneNumberID: "123"})
	msg, _ := a.Recv(context.Background())
	if msg != nil {
		t.Fatal("expected nil from empty buffer")
	}
}

func TestWhatsAppRecv_AfterWebhook(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{
		Token:          "tok",
		PhoneNumberID:  "123",
		AllowedNumbers: []string{"+15551234567"},
	})
	payload := `{"entry":[{"changes":[{"value":{"messages":[{"id":"w1","from":"+15551234567","timestamp":"1700000000","type":"text","text":{"body":"test"}}]}}]}]}`
	_, _ = a.ProcessWebhook([]byte(payload))
	msg, _ := a.Recv(context.Background())
	if msg == nil || msg.Content != "test" {
		t.Fatal("expected message with content 'test'")
	}
}

func TestWhatsAppIsSenderAllowed_Direct(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{AllowedNumbers: []string{"+15551234567"}})
	if !a.isSenderAllowed("+15551234567") {
		t.Error("listed number should be allowed")
	}
	if a.isSenderAllowed("+15559999999") {
		t.Error("unlisted number should be denied")
	}
}

func TestWhatsAppSend_InvalidE164(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{Token: "tok", PhoneNumberID: "123"})
	err := a.Send(context.Background(), OutboundMessage{RecipientID: "not-e164", Content: "hello"})
	if err == nil {
		t.Fatal("should error for invalid E.164 number")
	}
}

// ---------------------------------------------------------------------------
// media.go -- DownloadWhatsAppMedia error paths, checkIP additional ranges
// ---------------------------------------------------------------------------

func TestDownloadWhatsAppMedia_EmptyParams(t *testing.T) {
	ms := NewMediaService()

	_, err := ms.DownloadWhatsAppMedia(context.Background(), "", "token")
	if err == nil {
		t.Fatal("expected error for empty media ID")
	}
	_, err = ms.DownloadWhatsAppMedia(context.Background(), "media123", "")
	if err == nil {
		t.Fatal("expected error for empty token")
	}
}

// ---------------------------------------------------------------------------
// media.go -- DownloadWhatsAppMedia with mock (metadata + download steps)
// ---------------------------------------------------------------------------

func TestDownloadWhatsAppMedia_MetadataFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`server error`))
	}))
	defer srv.Close()

	ms := &MediaService{
		maxFileSize: defaultMaxFileSize,
		httpClient:  &http.Client{Timeout: 5 * time.Second},
		validateURL: func(s string) error { return nil },
	}
	_, err := ms.DownloadWhatsAppMedia(context.Background(), "media123", "token")
	// Will fail trying to reach the WhatsApp Graph API.
	if err == nil {
		t.Fatal("expected error")
	}
}
