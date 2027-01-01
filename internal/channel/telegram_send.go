// Code organization: part of package channel, split from telegram.go (~500-line cap).
package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"roboticus/internal/textutil"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/rs/zerolog/log"
)

// Send sends a message through the Telegram Bot API.
// Sends typing indicator first, chunks at 4096 chars,
// tries MarkdownV2 with fallback to plain text.
func (t *TelegramAdapter) Send(ctx context.Context, msg OutboundMessage) error {
	if strings.TrimSpace(msg.Content) == "" {
		if !t.sendFirstAudio(ctx, msg) {
			return nil // Telegram rejects empty messages (400 Bad Request)
		}
		return nil
	}

	// Best-effort typing indicator.
	t.sendChatAction(ctx, msg.RecipientID, "typing")
	if t.sendFirstAudio(ctx, msg) {
		return nil
	}

	if raw, ok := rawOutboundContent(msg); ok {
		rawChunks := chunkText(raw, 4096)
		for i, rawChunk := range rawChunks {
			formattedChunk := FormatFor("telegram").Format(rawChunk)
			if err := t.sendMessage(ctx, msg.RecipientID, formattedChunk, rawChunk, lastChunkMarkup(msg, i, len(rawChunks))); err != nil {
				return err
			}
		}
		return nil
	}

	chunks := chunkText(msg.Content, 4096)
	for i, chunk := range chunks {
		if err := t.sendMessage(ctx, msg.RecipientID, chunk, telegramUnescapeMarkdownV2(chunk), lastChunkMarkup(msg, i, len(chunks))); err != nil {
			return err
		}
	}
	return nil
}

func (t *TelegramAdapter) sendFirstAudio(ctx context.Context, msg OutboundMessage) bool {
	for _, media := range msg.Media {
		if media.Type != MediaAudio || len(media.Data) == 0 {
			continue
		}
		t.sendChatAction(ctx, msg.RecipientID, "upload_voice")
		if err := t.sendVoice(ctx, msg.RecipientID, msg.Content, media); err != nil {
			log.Warn().Err(err).Str("channel", "telegram").Msg("telegram response audio send failed; falling back to text")
			return false
		}
		return true
	}
	return false
}

func (t *TelegramAdapter) sendVoice(ctx context.Context, chatID, caption string, media MediaAttachment) error {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("chat_id", chatID); err != nil {
		return err
	}
	if trimmed := strings.TrimSpace(caption); trimmed != "" {
		if len(trimmed) > 1024 {
			trimmed = textutil.TruncateBytes(trimmed, 1024)
		}
		if err := writer.WriteField("caption", trimmed); err != nil {
			return err
		}
	}
	filename := firstNonEmpty(media.Filename, "assistant-response.ogg")
	part, err := writer.CreateFormFile("voice", filename)
	if err != nil {
		return err
	}
	if _, err := part.Write(media.Data); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", t.apiURL("sendVoice"), &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("telegram sendVoice %d: %s", resp.StatusCode, string(respBody))
	}
	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(respBody, &result); err == nil && !result.OK {
		return fmt.Errorf("telegram sendVoice failed: %s", result.Description)
	}
	return nil
}

func rawOutboundContent(msg OutboundMessage) (string, bool) {
	if msg.Metadata == nil {
		return "", false
	}
	raw, ok := msg.Metadata["raw_content"].(string)
	if !ok || strings.TrimSpace(raw) == "" {
		return "", false
	}
	return raw, true
}

func telegramUnescapeMarkdownV2(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	escaped := false
	for _, r := range text {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		b.WriteRune(r)
	}
	if escaped {
		b.WriteRune('\\')
	}
	return b.String()
}

// sendMessage sends one chunk. markup, when not nil, is the reply_markup (the approval buttons).
func (t *TelegramAdapter) sendMessage(ctx context.Context, chatID, text, plainFallback string, markup any) error {
	// Try MarkdownV2 first.
	err := t.postMessage(ctx, chatID, text, "MarkdownV2", markup)
	if err != nil {
		// Fallback to plain text.
		return t.postMessage(ctx, chatID, plainFallback, "", markup)
	}
	return nil
}

func (t *TelegramAdapter) postMessage(ctx context.Context, chatID, text, parseMode string, markup any) error {
	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if markup != nil {
		payload["reply_markup"] = markup
	}
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, "POST", t.apiURL("sendMessage"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("telegram sendMessage %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

// SendTyping sends a "typing" chat action indicator.
// Implements the TypingIndicator interface.
func (t *TelegramAdapter) SendTyping(ctx context.Context, chatID string) {
	t.sendChatAction(ctx, chatID, "typing")
}

func (t *TelegramAdapter) sendChatAction(ctx context.Context, chatID, action string) {
	payload := map[string]any{
		"chat_id": chatID,
		"action":  action,
	}
	body, _ := json.Marshal(payload)
	req, _ := http.NewRequestWithContext(ctx, "POST", t.apiURL("sendChatAction"), bytes.NewReader(body))
	if req == nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}
