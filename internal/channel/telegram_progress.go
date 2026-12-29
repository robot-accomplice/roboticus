package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// ProgressMessageAdapter is an optional capability for channels that support a
// single live-updating status message that can be edited in place and deleted
// when the final reply is ready (#441).
type ProgressMessageAdapter interface {
	SendProgressMessage(ctx context.Context, chatID, text string) (messageID string, err error)
	EditProgressMessage(ctx context.Context, chatID, messageID, text string) error
	DeleteProgressMessage(ctx context.Context, chatID, messageID string) error
}

// SendProgressMessage posts a plain-text status message and returns its Telegram message_id.
func (t *TelegramAdapter) SendProgressMessage(ctx context.Context, chatID, text string) (string, error) {
	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.apiURL("sendMessage"), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("telegram sendMessage %d: %s", resp.StatusCode, string(respBody))
	}
	var parsed struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      struct {
			MessageID int64 `json:"message_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", fmt.Errorf("telegram sendMessage decode: %w", err)
	}
	if !parsed.OK || parsed.Result.MessageID == 0 {
		return "", fmt.Errorf("telegram sendMessage failed: %s", parsed.Description)
	}
	return strconv.FormatInt(parsed.Result.MessageID, 10), nil
}

// EditProgressMessage updates an existing plain-text status message in place.
func (t *TelegramAdapter) EditProgressMessage(ctx context.Context, chatID, messageID, text string) error {
	err := t.call(ctx, "editMessageText", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
		"text":       text,
	})
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "message is not modified") {
		return nil
	}
	return err
}

// DeleteProgressMessage removes a temporary progress message once the final reply is ready.
func (t *TelegramAdapter) DeleteProgressMessage(ctx context.Context, chatID, messageID string) error {
	return t.call(ctx, "deleteMessage", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
	})
}
