package channel

import "testing"

func TestWhatsAppAdapter_VerifyWebhookConstantTimeAndFailClosed(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{VerifyToken: "secret-token-123"})
	if ch, ok := a.VerifyWebhook("subscribe", "secret-token-123", "chal-1"); !ok || ch != "chal-1" {
		t.Fatalf("expected valid subscribe challenge to succeed, got ch=%q ok=%v", ch, ok)
	}
	if _, ok := a.VerifyWebhook("subscribe", "secret-token-124", "chal-1"); ok {
		t.Fatal("mismatched verify token must be rejected")
	}
	if _, ok := a.VerifyWebhook("unsubscribe", "secret-token-123", "chal-1"); ok {
		t.Fatal("non-subscribe mode must be rejected")
	}

	emptyCfg := NewWhatsAppAdapter(WhatsAppConfig{VerifyToken: ""})
	if _, ok := emptyCfg.VerifyWebhook("subscribe", "", "chal-1"); ok {
		t.Fatal("unconfigured empty verify token must fail closed")
	}
}
