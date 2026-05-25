package routes

import (
	"context"
	"crypto/subtle"
	"io"
	"net/http"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/pipeline"
)

type webhookBatchParser interface {
	ProcessWebhookBatch(data []byte) ([]channel.InboundMessage, error)
}

type telegramWebhookVerifier interface {
	ValidateWebhookSecret(secret string) bool
}

type inboundMessageClaimer interface {
	ClaimInboundMessage(ctx context.Context, platform, chatID, messageID string) (bool, error)
}

type whatsappWebhookVerifier interface {
	VerifyWebhook(mode, token, challenge string) (string, bool)
	ValidateWebhookSignature(body []byte, signature string) bool
}

func inboundToPipelineInput(msg channel.InboundMessage) pipeline.Input {
	channel.SanitizeInbound(&msg)
	return pipeline.Input{
		Content:  msg.Content,
		Platform: msg.Platform,
		SenderID: msg.SenderID,
		ChatID:   msg.ChatID,
		Claim: &pipeline.ChannelClaimContext{
			SenderID:            msg.SenderID,
			ChatID:              msg.ChatID,
			Platform:            msg.Platform,
			SenderInAllowlist:   true,
			AllowlistConfigured: true,
		},
	}
}

// --- Webhooks ---

// WebhookTelegram handles inbound Telegram webhook messages.
// The adapter owns Telegram payload normalization; the route only bridges
// normalized inbound messages into the pipeline.
func WebhookTelegram(p pipeline.Runner, parser webhookBatchParser, verifier telegramWebhookVerifier, claimer inboundMessageClaimer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if parser == nil {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "note": "telegram adapter not configured"})
			return
		}
		if verifier == nil || !verifier.ValidateWebhookSecret(r.Header.Get("X-Telegram-Bot-Api-Secret-Token")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			log.Warn().Err(err).Msg("telegram webhook: failed to read body")
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
		msgs, err := parser.ProcessWebhookBatch(body)
		if err != nil {
			log.Warn().Err(err).Msg("telegram webhook: invalid JSON body")
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
		if len(msgs) == 0 {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "note": "non-text update ignored"})
			return
		}

		processed := 0
		duplicates := 0
		var lastOutcome *pipeline.Outcome
		for _, msg := range msgs {
			if msg.Content == "" && len(msg.Media) == 0 {
				continue
			}
			claimed, err := claimInboundMessage(r.Context(), claimer, msg)
			if err != nil {
				log.Error().Err(err).Str("platform", msg.Platform).Str("chat", msg.ChatID).Str("message_id", msg.ID).Msg("telegram webhook: inbound dedup claim failed")
				http.Error(w, "inbound message claim failed", http.StatusInternalServerError)
				return
			}
			if !claimed {
				duplicates++
				continue
			}
			outcome, err := pipeline.RunPipeline(r.Context(), p, pipeline.PresetChannel(msg.Platform), inboundToPipelineInput(msg))
			if err != nil {
				log.Error().Err(err).Str("platform", "telegram").Msg("pipeline error on webhook")
				writeJSON(w, http.StatusOK, map[string]string{"status": "error", "detail": err.Error()})
				return
			}
			processed++
			lastOutcome = outcome
		}
		if processed == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "note": "non-text or duplicate update ignored", "duplicates": duplicates})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"status":     "processed",
			"processed":  processed,
			"duplicates": duplicates,
			"session_id": lastOutcome.SessionID,
			"response":   lastOutcome.Content,
		})
	}
}

// WebhookWhatsAppVerify handles WhatsApp webhook verification challenge.
// verifyToken must match the token configured in the Meta developer console.
func WebhookWhatsAppVerify(verifier whatsappWebhookVerifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if verifier == nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mode := r.URL.Query().Get("hub.mode")
		token := r.URL.Query().Get("hub.verify_token")
		challenge := r.URL.Query().Get("hub.challenge")

		if mode != "subscribe" || challenge == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}

		expected, ok := verifier.VerifyWebhook(mode, token, challenge)
		if !ok || subtle.ConstantTimeCompare([]byte(expected), []byte(challenge)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte(expected)); err != nil {
			log.Trace().Err(err).Msg("webhook: challenge response write failed")
		}
	}
}

// WebhookWhatsApp handles inbound WhatsApp messages from the Meta webhook API.
// The adapter owns signature verification and payload normalization; the route
// only bridges normalized inbound messages into the pipeline.
func WebhookWhatsApp(p pipeline.Runner, parser webhookBatchParser, verifier whatsappWebhookVerifier, claimer inboundMessageClaimer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if parser == nil || verifier == nil {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "note": "whatsapp adapter not configured"})
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			log.Warn().Err(err).Msg("whatsapp webhook: failed to read body")
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}
		if !verifier.ValidateWebhookSignature(body, r.Header.Get("X-Hub-Signature-256")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		msgs, err := parser.ProcessWebhookBatch(body)
		if err != nil {
			log.Warn().Err(err).Msg("whatsapp webhook: invalid JSON body")
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
			return
		}

		processed := 0
		duplicates := 0
		for _, msg := range msgs {
			if msg.Content == "" {
				continue
			}
			claimed, err := claimInboundMessage(r.Context(), claimer, msg)
			if err != nil {
				log.Error().Err(err).Str("platform", msg.Platform).Str("chat", msg.ChatID).Str("message_id", msg.ID).Msg("whatsapp webhook: inbound dedup claim failed")
				http.Error(w, "inbound message claim failed", http.StatusInternalServerError)
				return
			}
			if !claimed {
				duplicates++
				continue
			}
			_, err = pipeline.RunPipeline(r.Context(), p, pipeline.PresetChannel(msg.Platform), inboundToPipelineInput(msg))
			if err != nil {
				log.Error().Err(err).Str("platform", "whatsapp").Str("from", msg.SenderID).Msg("pipeline error on webhook")
			} else {
				processed++
			}
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"status":     "ok",
			"processed":  processed,
			"duplicates": duplicates,
		})
	}
}

func claimInboundMessage(ctx context.Context, claimer inboundMessageClaimer, msg channel.InboundMessage) (bool, error) {
	if claimer == nil || msg.ID == "" {
		return true, nil
	}
	return claimer.ClaimInboundMessage(ctx, msg.Platform, msg.ChatID, msg.ID)
}
