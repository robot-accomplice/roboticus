package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/pipeline"
)

type webhookStubRunner struct {
	inputs []pipeline.Input
}

func (r *webhookStubRunner) Run(_ context.Context, _ pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.inputs = append(r.inputs, input)
	return &pipeline.Outcome{SessionID: "s1", Content: "ok"}, nil
}

type webhookStubDeduper struct {
	seen map[string]bool
}

func (d *webhookStubDeduper) ClaimInboundMessage(_ context.Context, platform, chatID, messageID string) (bool, error) {
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	key := platform + "/" + chatID + "/" + messageID
	if d.seen[key] {
		return false, nil
	}
	d.seen[key] = true
	return true, nil
}

type stubBatchParser struct {
	msgs []channel.InboundMessage
	err  error
}

func (s stubBatchParser) ProcessWebhookBatch(_ []byte) ([]channel.InboundMessage, error) {
	return s.msgs, s.err
}

type stubTelegramWebhook struct {
	stubBatchParser
	secret string
}

func (s stubTelegramWebhook) ValidateWebhookSecret(secret string) bool {
	return s.secret != "" && secret == s.secret
}

type stubWhatsAppWebhook struct {
	stubBatchParser
	verifyOK  bool
	sigOK     bool
	challenge string
}

func (s stubWhatsAppWebhook) VerifyWebhook(_, _, challenge string) (string, bool) {
	if !s.verifyOK {
		return "", false
	}
	if s.challenge != "" {
		return s.challenge, true
	}
	return challenge, true
}

func (s stubWhatsAppWebhook) ValidateWebhookSignature(_ []byte, _ string) bool {
	return s.sigOK
}

func TestWebhookTelegram_UsesAdapterNormalizedMessage(t *testing.T) {
	runner := &webhookStubRunner{}
	parser := stubTelegramWebhook{
		stubBatchParser: stubBatchParser{
			msgs: []channel.InboundMessage{{
				Platform: "telegram",
				SenderID: "99",
				ChatID:   "111",
				Content:  "hello",
			}},
		},
		secret: "secret-token",
	}
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/telegram", strings.NewReader(`{"ignored":true}`))
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", "secret-token")
	rec := httptest.NewRecorder()

	// This test is about ADAPTER NORMALIZATION, not authority, so it supplies facts saying the sender is
	// allowlisted. It used to pass nothing and assert SenderInAllowlist anyway -- which passed only
	// because the route hardcoded it, so the assertion pinned the bypass rather than a behavior.
	//
	// Its old failure message named the original conflation: "missing ACCEPTED-CHANNEL claim". The
	// webhook secret proves the request came from Telegram -- the TRANSPORT. It says nothing about WHO
	// is messaging. Allowlist membership is a fact about the sender and only the daemon can answer it.
	allowlisted := func(_ context.Context, _, _, _ string) ClaimFacts {
		return ClaimFacts{SenderInAllowlist: true}
	}
	WebhookTelegram(runner, parser, parser, nil, allowlisted).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if len(runner.inputs) != 1 {
		t.Fatalf("inputs = %d, want 1", len(runner.inputs))
	}
	if got := runner.inputs[0]; got.Platform != "telegram" || got.SenderID != "99" || got.ChatID != "111" || got.Content != "hello" {
		t.Fatalf("unexpected input: %+v", got)
	}
	// The claim now REFLECTS the facts rather than asserting them.
	if runner.inputs[0].Claim == nil || !runner.inputs[0].Claim.SenderInAllowlist {
		t.Fatalf("the allowlist fact did not reach the claim: %+v", runner.inputs[0].Claim)
	}
}

func TestWebhookTelegram_RejectsMissingOrWrongSecretBeforePipeline(t *testing.T) {
	for _, tc := range []struct {
		name   string
		header string
	}{
		{name: "missing"},
		{name: "wrong", header: "wrong-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &webhookStubRunner{}
			parser := stubTelegramWebhook{
				stubBatchParser: stubBatchParser{
					msgs: []channel.InboundMessage{{
						Platform: "telegram",
						SenderID: "99",
						ChatID:   "111",
						Content:  "hello",
					}},
				},
				secret: "secret-token",
			}
			req := httptest.NewRequest(http.MethodPost, "/api/webhooks/telegram", strings.NewReader(`{"ignored":true}`))
			if tc.header != "" {
				req.Header.Set("X-Telegram-Bot-Api-Secret-Token", tc.header)
			}
			rec := httptest.NewRecorder()

			WebhookTelegram(runner, parser, parser, nil, nil).ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
			}
			if len(runner.inputs) != 0 {
				t.Fatalf("pipeline should not run on unauthenticated Telegram webhook, inputs=%d", len(runner.inputs))
			}
		})
	}
}

func TestWebhookTelegram_DeduplicatesBeforePipeline(t *testing.T) {
	runner := &webhookStubRunner{}
	parser := stubTelegramWebhook{
		stubBatchParser: stubBatchParser{
			msgs: []channel.InboundMessage{
				{ID: "42", Platform: "telegram", SenderID: "99", ChatID: "111", Content: "hello"},
				{ID: "42", Platform: "telegram", SenderID: "99", ChatID: "111", Content: "hello again"},
			},
		},
		secret: "secret-token",
	}
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/telegram", strings.NewReader(`{"ignored":true}`))
	req.Header.Set("X-Telegram-Bot-Api-Secret-Token", "secret-token")
	rec := httptest.NewRecorder()

	WebhookTelegram(runner, parser, parser, &webhookStubDeduper{}, nil).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if len(runner.inputs) != 1 {
		t.Fatalf("pipeline inputs = %d, want 1", len(runner.inputs))
	}
	if runner.inputs[0].Content != "hello" {
		t.Fatalf("processed content = %q, want first message only", runner.inputs[0].Content)
	}
}

func TestWebhookWhatsApp_UsesBatchParserAndSkipsEmptyContent(t *testing.T) {
	runner := &webhookStubRunner{}
	parser := stubWhatsAppWebhook{
		stubBatchParser: stubBatchParser{
			msgs: []channel.InboundMessage{
				{Platform: "whatsapp", SenderID: "+1", ChatID: "+1", Content: ""},
				{Platform: "whatsapp", SenderID: "+2", ChatID: "+2", Content: "hello"},
			},
		},
		verifyOK: true,
		sigOK:    true,
	}
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/whatsapp", strings.NewReader(`{"entry":[]}`))
	req.Header.Set("X-Hub-Signature-256", "sig")
	rec := httptest.NewRecorder()

	WebhookWhatsApp(runner, parser, parser, nil, nil).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if len(runner.inputs) != 1 {
		t.Fatalf("inputs = %d, want 1", len(runner.inputs))
	}
	if got := runner.inputs[0]; got.SenderID != "+2" || got.ChatID != "+2" || got.Content != "hello" {
		t.Fatalf("unexpected input: %+v", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["processed"] != float64(1) {
		t.Fatalf("processed = %v", body["processed"])
	}
}

func TestWebhookWhatsAppVerify_UsesVerifier(t *testing.T) {
	verifier := stubWhatsAppWebhook{
		verifyOK:  true,
		challenge: "abc123",
	}
	req := httptest.NewRequest(http.MethodGet, "/api/webhooks/whatsapp?hub.mode=subscribe&hub.verify_token=t&hub.challenge=abc123", nil)
	rec := httptest.NewRecorder()

	WebhookWhatsAppVerify(verifier).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.TrimSpace(rec.Body.String()) != "abc123" {
		t.Fatalf("challenge = %q", rec.Body.String())
	}
}

// A photo, voice note or video with no caption has empty Content and its attachment in Media.
// The WhatsApp webhook checked Content only, so it dropped every such message the adapter had
// parsed, while the Telegram webhook kept them.
func TestWebhookWhatsApp_KeepsMediaOnlyMessages(t *testing.T) {
	runner := &webhookStubRunner{}
	parser := stubWhatsAppWebhook{
		stubBatchParser: stubBatchParser{
			msgs: []channel.InboundMessage{
				{Platform: "whatsapp", SenderID: "+3", ChatID: "+3", Content: "",
					Media: []channel.MediaAttachment{{Type: channel.MediaImage, SourceURL: "media-id-1"}}},
			},
		},
		verifyOK: true,
		sigOK:    true,
	}
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/whatsapp", strings.NewReader(`{"entry":[]}`))
	req.Header.Set("X-Hub-Signature-256", "sig")
	rec := httptest.NewRecorder()

	WebhookWhatsApp(runner, parser, parser, nil, nil).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if len(runner.inputs) != 1 {
		t.Fatalf("pipeline inputs = %d, want the media-only message processed", len(runner.inputs))
	}
}
