package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"
)

// telegram_poll.go — the Telegram long-poll receive path, split from telegram.go by
// responsibility (~500-line cap). Sending lives in telegram_send.go, inbound normalization in
// telegram_inbound.go, addressing in telegram_addressing.go.

// Recv polls getUpdates and returns the next buffered message.
func (t *TelegramAdapter) Recv(ctx context.Context) (*InboundMessage, error) {
	log.Trace().Msg("telegram: polling getUpdates")
	t.mu.Lock()
	if msg, remaining, ok := popInboundMessage(t.messageBuffer); ok {
		t.messageBuffer = remaining
		t.mu.Unlock()
		return &msg, nil
	}
	lastID := t.lastUpdateID
	t.mu.Unlock()

	params := map[string]any{
		"timeout":         t.cfg.PollTimeout,
		"allowed_updates": []string{"message", "callback_query"},
	}
	if lastID > 0 {
		params["offset"] = lastID + 1
	}

	body, _ := json.Marshal(params)
	req, err := http.NewRequestWithContext(ctx, "POST", t.apiURL("getUpdates"), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfter := resp.Header.Get("Retry-After")
		if secs, err := strconv.Atoi(retryAfter); err == nil {
			// Wait on the CONTEXT, never a bare time.Sleep: Retry-After is server-chosen and can be
			// minutes, and an uninterruptible sleep held the shared poll loop for that whole window
			// AND ignored shutdown. The backoff still holds; a cancelled daemon now exits at once.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(secs) * time.Second):
			}
		}
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("telegram getUpdates %d: %s", resp.StatusCode, string(errBody))
	}

	var result struct {
		OK     bool `json:"ok"`
		Result []struct {
			UpdateID      int64                   `json:"update_id"`
			Message       *telegramMessagePayload `json:"message"`
			CallbackQuery *telegramCallbackQuery  `json:"callback_query"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("telegram decode: %w", err)
	}
	if !result.OK {
		return nil, fmt.Errorf("telegram API returned ok=false")
	}

	if len(result.Result) > 0 {
		log.Debug().Int("updates", len(result.Result)).Msg("telegram: received updates")
	}

	var messages []InboundMessage
	for _, update := range result.Result {
		t.mu.Lock()
		if update.UpdateID > t.lastUpdateID {
			t.lastUpdateID = update.UpdateID
		}
		t.mu.Unlock()

		if update.CallbackQuery != nil {
			if press := t.pressFromCallback(update.CallbackQuery); press != nil {
				messages = append(messages, *press)
			}
			continue
		}
		inbound, err := t.inboundFromUpdate(ctx, update.Message)
		if err != nil {
			return nil, err
		}
		if inbound != nil {
			messages = append(messages, *inbound)
		}
	}

	if len(messages) == 0 {
		return nil, nil
	}

	t.mu.Lock()
	t.messageBuffer = appendInboundMessages("telegram", t.messageBuffer, messages[1:]...)
	t.mu.Unlock()
	return &messages[0], nil
}

// inboundFromUpdate converts a single Telegram update message into a canonical
// InboundMessage, hydrating media and enforcing the chat allowlist. Returns
// (nil, nil) when the update should be skipped (empty, no chat, or not allowed).
