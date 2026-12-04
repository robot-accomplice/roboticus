// Code organization: part of package channel, split from telegram.go by responsibility (approval
// buttons, KOP-310) to honor the ~500-line cap.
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
	"time"
)

// telegramCallbackQuery is the part of a callback_query update the adapter reads.
type telegramCallbackQuery struct {
	ID   string `json:"id"`
	From *struct {
		ID int64 `json:"id"`
	} `json:"from"`
	Message *telegramMessagePayload `json:"message"`
	Data    string                  `json:"data"`
}

// lastChunkMarkup returns the approval buttons for the last chunk of a message that asks about an
// approval, and nil otherwise. The buttons go under the whole question.
func lastChunkMarkup(msg OutboundMessage, i, n int) any {
	if msg.ApprovalButtonsFor == "" || i != n-1 {
		return nil
	}
	return telegramApprovalMarkup(msg.ApprovalButtonsFor)
}

func telegramApprovalMarkup(approvalID string) map[string]any {
	return map[string]any{"inline_keyboard": [][]map[string]string{{
		{"text": approvalApproveLabel, "callback_data": approvalPressData(ApprovalDecisionApprove, approvalID)},
		{"text": approvalRejectLabel, "callback_data": approvalPressData(ApprovalDecisionDeny, approvalID)},
	}}}
}

// pressFromCallback turns a press of an approval button into an inbound event, or nil when the
// press is not one of this engine's approval buttons or the chat is not admitted.
//
// THE PRESSER IS from.id OF THE CALLBACK. Telegram fills it from the account that pressed, and
// the update arrives on the bot's own getUpdates or on the webhook that checks the secret token.
// The callback data names the request only.
//
// Both ingress paths call this, so a press is read the same way whichever one is configured.
func (t *TelegramAdapter) pressFromCallback(cq *telegramCallbackQuery) *InboundMessage {
	if cq == nil || cq.From == nil || cq.Message == nil || cq.Message.Chat == nil {
		return nil
	}
	decision, token, ok := parseApprovalPressData(cq.Data)
	if !ok {
		return nil
	}
	chatID := cq.Message.Chat.ID
	senderID := strconv.FormatInt(cq.From.ID, 10)
	if !t.admissionGateAllows(chatID, "") {
		notifyDeniedSender("telegram", senderID)
		return nil
	}
	return &InboundMessage{
		// The callback query id is unique to one press.
		ID:        "callback:" + cq.ID,
		Platform:  "telegram",
		SenderID:  senderID,
		ChatID:    strconv.FormatInt(chatID, 10),
		Timestamp: time.Now(),
		ApprovalPress: &ApprovalPress{
			Decision: decision, Token: token,
			MessageRef:   strconv.FormatInt(cq.Message.MessageID, 10),
			CallbackID:   cq.ID,
			OriginalText: cq.Message.Text,
		},
	}
}

// AnswerApprovalPress answers the callback, which Telegram requires to stop the button's spinner,
// with the outcome as a short notice to the presser. A final outcome also replaces the question's
// buttons with the outcome, so nobody presses a stale button.
func (t *TelegramAdapter) AnswerApprovalPress(ctx context.Context, chatID, _ string, press ApprovalPress, text string, final bool) error {
	var errs []string
	if press.CallbackID != "" {
		if err := t.call(ctx, "answerCallbackQuery", map[string]any{
			"callback_query_id": press.CallbackID, "text": text,
		}); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if final && press.MessageRef != "" {
		// Plain text, no parse mode: the original text came back from Telegram already rendered.
		if err := t.call(ctx, "editMessageText", map[string]any{
			"chat_id": chatID, "message_id": press.MessageRef,
			"text":         strings.TrimSpace(press.OriginalText + "\n\n" + text),
			"reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{}},
		}); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("telegram approval answer: %s", strings.Join(errs, "; "))
	}
	return nil
}

// call POSTs a JSON payload to a Bot API method and checks the status.
func (t *TelegramAdapter) call(ctx context.Context, method string, payload map[string]any) error {
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.apiURL(method), bytes.NewReader(body))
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
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("telegram %s %d: %s", method, resp.StatusCode, string(respBody))
	}
	return nil
}
