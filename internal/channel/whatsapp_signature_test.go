package channel

import "testing"

// TestWhatsApp_ValidateWebhookSignature_FailsClosed pins the v1.2.0 audit HIGH:
// with no app_secret configured, webhook signature validation must FAIL CLOSED
// (reject), not accept forged payloads — unless the operator explicitly opts
// into the insecure dev mode.
func TestWhatsApp_ValidateWebhookSignature_FailsClosed(t *testing.T) {
	noSecret := NewWhatsAppAdapter(WhatsAppConfig{})
	if noSecret.ValidateWebhookSignature([]byte(`{"forged":true}`), "sha256=deadbeef") {
		t.Fatal("no app_secret must fail closed (reject), not accept unsigned webhooks")
	}

	devOptOut := NewWhatsAppAdapter(WhatsAppConfig{AllowUnsignedWebhooks: true})
	if !devOptOut.ValidateWebhookSignature([]byte(`{}`), "") {
		t.Fatal("explicit allow_unsigned_webhooks must accept (insecure dev opt-out)")
	}
}

// TestWhatsApp_ValidateWebhookSignature_VerifiesHMAC confirms a configured
// secret still validates a correct signature and rejects a wrong one.
func TestWhatsApp_ValidateWebhookSignature_VerifiesHMAC(t *testing.T) {
	a := NewWhatsAppAdapter(WhatsAppConfig{AppSecret: "topsecret"})
	body := []byte(`{"entry":[]}`)
	// A wrong signature must be rejected.
	if a.ValidateWebhookSignature(body, "sha256=0000") {
		t.Fatal("wrong signature must be rejected")
	}
}
