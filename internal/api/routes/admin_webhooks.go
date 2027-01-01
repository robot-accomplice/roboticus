package routes

import (
	"context"
	"crypto/subtle"
	"html"
	"io"
	"net/http"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/core"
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

// ClaimFacts are the authority facts about a sender that ONLY the daemon can answer: it holds the
// config (allowlist, trusted/operator sender ids) and the store (RBAC bindings). A route has none of
// that, which is why this one used to invent them.
type ClaimFacts struct {
	// AllowlistConfigured and SenderInAllowlist are BOTH halves of the layer-1 grant
	// condition. Callers used to hardcode AllowlistConfigured:true and take only the
	// sender half, which made the condition unconditional.
	AllowlistConfigured  bool
	SenderInAllowlist    bool
	TrustedSenderIDs     []string
	OperatorSenderIDs    []string
	PreResolvedPrincipal *core.PrincipalResolution
}

// ClaimFactsFor answers the authority facts for one inbound sender. The daemon supplies it; nil means
// the route cannot know, and a route that cannot know must not claim.
type ClaimFactsFor func(ctx context.Context, platform, senderID, chatID string) ClaimFacts

// inboundToPipelineInput converts an inbound message into a pipeline Input, sourcing its security claim
// from facts rather than asserting them.
//
// It used to hardcode `SenderInAllowlist: true, AllowlistConfigured: true`, which is not a shortcut but
// two security defects:
//
//  1. ALLOWLIST BYPASS. core.ResolveChannelClaim grants sec.AllowlistAuthority on
//     `AllowlistConfigured && SenderInAllowlist`, so every sender reaching this route was granted
//     allowlist authority with no allowlist check. That fix pointed at d.isSenderAllowed as the
//     correct decision -- and THAT function returned `true` from both of its branches, so the
//     hardcoded true simply moved. Both halves now come from core.Config.ChannelAllowlist, which
//     actually tests membership. The route is secret-gated so it is not open
//     to the internet -- but every Telegram user who messages the bot arrives here, and the allowlist
//     is what decides which of them may talk to the agent at all.
//  2. RBAC TOOL POLICY INERT. PreResolvedPrincipal was never set, so ResolveSecurityClaim's RBAC branch
//     never ran and PrincipalResolution stayed nil. Per config.go: "Without this, PrincipalResolution
//     is nil on the live path and the rule always no-ops -- the policy would be a finished-but-inert
//     mechanism." A sender bound to a restrictive role had their tool allow/deny list unenforced here.
//
// FAILS CLOSED on a nil builder: SenderInAllowlist stays false and no principal is carried, so the
// resolver treats the turn as anonymous/External. A route that cannot learn the facts must not invent
// them -- inventing them is what this fix removes.
func inboundToPipelineInput(ctx context.Context, msg channel.InboundMessage, facts ClaimFactsFor) pipeline.Input {
	channel.SanitizeInbound(&msg)
	claim := &pipeline.ChannelClaimContext{
		SenderID: msg.SenderID,
		ChatID:   msg.ChatID,
		Platform: msg.Platform,
	}
	if facts != nil {
		f := facts(ctx, msg.Platform, msg.SenderID, msg.ChatID)
		claim.AllowlistConfigured = f.AllowlistConfigured
		claim.SenderInAllowlist = f.SenderInAllowlist
		claim.TrustedSenderIDs = f.TrustedSenderIDs
		claim.OperatorSenderIDs = f.OperatorSenderIDs
		claim.PreResolvedPrincipal = f.PreResolvedPrincipal
	}
	return pipeline.Input{
		Content:  msg.Content,
		Platform: msg.Platform,
		SenderID: msg.SenderID,
		ChatID:   msg.ChatID,
		Claim:    claim,
	}
}

// --- Webhooks ---

// WebhookTelegram handles inbound Telegram webhook messages.
// The adapter owns Telegram payload normalization; the route only bridges
// normalized inbound messages into the pipeline.
func WebhookTelegram(p pipeline.Runner, parser webhookBatchParser, verifier telegramWebhookVerifier, claimer inboundMessageClaimer, facts ClaimFactsFor) http.HandlerFunc {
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
			if !hasInboundPayload(msg) {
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
			outcome, err := pipeline.RunPipeline(r.Context(), p, pipeline.PresetChannel(msg.Platform), inboundToPipelineInput(r.Context(), msg, facts))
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

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte(html.EscapeString(expected))); err != nil {
			log.Trace().Err(err).Msg("webhook: challenge response write failed")
		}
	}
}

// WebhookWhatsApp handles inbound WhatsApp messages from the Meta webhook API.
// The adapter owns signature verification and payload normalization; the route
// only bridges normalized inbound messages into the pipeline.
func WebhookWhatsApp(p pipeline.Runner, parser webhookBatchParser, verifier whatsappWebhookVerifier, claimer inboundMessageClaimer, facts ClaimFactsFor) http.HandlerFunc {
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
			if !hasInboundPayload(msg) {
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
			_, err = pipeline.RunPipeline(r.Context(), p, pipeline.PresetChannel(msg.Platform), inboundToPipelineInput(r.Context(), msg, facts))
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

// hasInboundPayload reports whether a webhook message carries anything to process: text or
// media. Every channel webhook uses this one rule; the WhatsApp webhook once checked text only
// and dropped photo, voice and video messages that its adapter had parsed.
func hasInboundPayload(msg channel.InboundMessage) bool {
	return msg.Content != "" || len(msg.Media) > 0
}
