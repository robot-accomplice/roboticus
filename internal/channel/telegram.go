package channel

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/httpx"
)

// TelegramConfig holds Telegram Bot API connection parameters.
type TelegramConfig struct {
	Token          string  `mapstructure:"token"`
	PollTimeout    int     `mapstructure:"poll_timeout"` // seconds, default 30
	AllowedChatIDs []int64 `mapstructure:"allowed_chat_ids"`
	DenyOnEmpty    bool    `mapstructure:"deny_on_empty"` // secure default: true
	WebhookSecret  string  `mapstructure:"webhook_secret"`
}

// TelegramAdapter implements Adapter for the Telegram Bot API.
type TelegramAdapter struct {
	cfg           TelegramConfig
	client        httpx.HTTPDoer
	lastUpdateID  int64
	mu            sync.Mutex
	messageBuffer []InboundMessage
	// botUsername is the bot's own @handle (lowercased, no "@"), fetched once via
	// getMe and cached, used to recognize @-mentions that address THIS bot. Empty
	// until resolved or if getMe fails (then mention-matching relies on reply-to-bot).
	botUsername         string
	botUsernameResolved bool
	// isChatAdmitted, when set, is the live admission checker (F18): a chat onboarded
	// in-chat via /admit passes the gate even when it is not in the static config
	// allowlist. nil outside the daemon (tests / pure config gating), where only the
	// config allowlist applies.
	isChatAdmitted func(chatID int64) bool
}

// SetChatAdmissionChecker wires the live in-chat group-admission gate (F18): a chat an
// operator admitted with /admit is allowed even if it is not in channels.telegram.
// allowed_chat_ids. The daemon supplies a checker backed by the RBAC admitted-chats table.
func (t *TelegramAdapter) SetChatAdmissionChecker(check func(chatID int64) bool) {
	t.isChatAdmitted = check
}

type telegramMessagePayload struct {
	MessageID int64 `json:"message_id"`
	From      *struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	} `json:"from"`
	Chat *struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	Date     int64                   `json:"date"`
	Text     string                  `json:"text"`
	Caption  string                  `json:"caption"`
	Voice    *telegramFile           `json:"voice"`
	Audio    *telegramFile           `json:"audio"`
	Video    *telegramFile           `json:"video"`
	Document *telegramFile           `json:"document"`
	Photo    []telegramPhoto         `json:"photo"`
	ReplyTo  *telegramMessagePayload `json:"reply_to_message"`
}

type telegramFile struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	FileName     string `json:"file_name"`
	MimeType     string `json:"mime_type"`
	FileSize     int64  `json:"file_size"`
}

type telegramPhoto struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	FileSize     int64  `json:"file_size"`
}

// NewTelegramAdapter creates a Telegram channel adapter.
func NewTelegramAdapter(cfg TelegramConfig) *TelegramAdapter {
	return NewTelegramAdapterWithHTTP(cfg, nil)
}

// NewTelegramAdapterWithHTTP creates a Telegram adapter with an injected HTTP client.
func NewTelegramAdapterWithHTTP(cfg TelegramConfig, httpClient httpx.HTTPDoer) *TelegramAdapter {
	if cfg.PollTimeout == 0 {
		cfg.PollTimeout = 30
	}
	if len(cfg.AllowedChatIDs) == 0 {
		cfg.DenyOnEmpty = true
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: time.Duration(cfg.PollTimeout+10) * time.Second,
		}
	}
	return &TelegramAdapter{
		cfg:    cfg,
		client: httpClient,
	}
}

func (t *TelegramAdapter) PlatformName() string { return "telegram" }

// ValidateWebhookSecret verifies Telegram's X-Telegram-Bot-Api-Secret-Token header.
func (t *TelegramAdapter) ValidateWebhookSecret(secret string) bool {
	if t.cfg.WebhookSecret == "" || secret == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(secret), []byte(t.cfg.WebhookSecret)) == 1
}

// DeleteWebhook removes any registered webhook so getUpdates polling works.
// Telegram returns 409 Conflict if both webhook and polling are active.
func (t *TelegramAdapter) DeleteWebhook(ctx context.Context) error {
	payload := []byte(`{"drop_pending_updates":true}`)
	req, err := http.NewRequestWithContext(ctx, "POST", t.apiURL("deleteWebhook"), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&result)
	if !result.OK {
		return fmt.Errorf("deleteWebhook failed: %s", result.Description)
	}
	return nil
}

func (t *TelegramAdapter) apiURL(method string) string {
	return fmt.Sprintf("https://api.telegram.org/bot%s/%s", t.cfg.Token, method)
}

// botUsernameLower returns the bot's own @handle (lowercased, no leading "@"),
// resolving it once via getMe and caching the result. It never blocks a second time:
// a failed getMe caches "" so the adapter degrades to reply-to-bot addressing rather
// than re-calling the API on every message. Used to match @-mentions of this bot.
func (t *TelegramAdapter) botUsernameLower(ctx context.Context) string {
	t.mu.Lock()
	resolved, cached := t.botUsernameResolved, t.botUsername
	t.mu.Unlock()
	if resolved {
		return cached
	}
	username := t.fetchBotUsername(ctx)
	t.mu.Lock()
	t.botUsername, t.botUsernameResolved = username, true
	t.mu.Unlock()
	return username
}

// fetchBotUsername calls getMe and returns the bot's username lowercased (no "@"),
// or "" on any error — the caller treats "" as "unknown handle" and falls back to
// reply-to-bot addressing, so a transient getMe failure never drops the gate open.
func (t *TelegramAdapter) fetchBotUsername(ctx context.Context) string {
	req, err := http.NewRequestWithContext(ctx, "POST", t.apiURL("getMe"), nil)
	if err != nil {
		return ""
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		OK     bool `json:"ok"`
		Result struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || !result.OK {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(result.Result.Username), "@"))
}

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
		"allowed_updates": []string{"message"},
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
			time.Sleep(time.Duration(secs) * time.Second)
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
			UpdateID int64                   `json:"update_id"`
			Message  *telegramMessagePayload `json:"message"`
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
func (t *TelegramAdapter) inboundFromUpdate(ctx context.Context, msg *telegramMessagePayload) (*InboundMessage, error) {
	if msg == nil || msg.Chat == nil {
		return nil, nil
	}
	media := telegramMediaAttachments(msg)
	if len(media) > 0 {
		var err error
		media, err = t.hydrateTelegramMedia(ctx, media)
		if err != nil {
			return nil, err
		}
	}
	content := telegramMessageContent(msg)
	if content == "" && len(media) == 0 {
		return nil, nil
	}

	chatID := strconv.FormatInt(msg.Chat.ID, 10)
	if !t.admissionGateAllows(msg.Chat.ID, content) {
		notifyDeniedSender("telegram", chatID)
		return nil, nil
	}

	senderID := ""
	if msg.From != nil {
		senderID = strconv.FormatInt(msg.From.ID, 10)
	}

	metadata := telegramInboundMetadata(msg, telegramBotIDFromToken(t.cfg.Token), t.botUsernameLower(ctx))

	return &InboundMessage{
		ID:        strconv.FormatInt(msg.MessageID, 10),
		Platform:  "telegram",
		SenderID:  senderID,
		ChatID:    chatID,
		Content:   content,
		Timestamp: time.Unix(msg.Date, 0),
		Media:     media,
		Metadata:  metadata,
	}, nil
}

func (t *TelegramAdapter) isChatAllowed(chatID int64) bool {
	for _, id := range t.cfg.AllowedChatIDs {
		if id == chatID {
			return true
		}
	}
	// Live in-chat admission (F18): a group an operator onboarded with /admit passes
	// even though it is not in the static config allowlist.
	if t.isChatAdmitted != nil && t.isChatAdmitted(chatID) {
		return true
	}
	if len(t.cfg.AllowedChatIDs) == 0 {
		return !t.cfg.DenyOnEmpty
	}
	return false
}

// admissionGateAllows is the SINGLE inbound gate both ingress paths (long-poll
// inboundFromUpdate and webhook ProcessWebhookBatch) share, so they cannot diverge. A
// not-yet-admitted chat is dropped EXCEPT for an /admit command, which must reach the daemon
// so an operator can onboard the group from inside it (F18); the daemon authority-gates the
// /admit, so letting only that one command through does not weaken the gate. Callers
// notifyDeniedSender on a false result.
func (t *TelegramAdapter) admissionGateAllows(chatID int64, content string) bool {
	if t.isChatAllowed(chatID) {
		return true
	}
	isAdmit, _ := ParseGroupAdmit(content)
	return isAdmit
}

// ProcessWebhook handles an incoming Telegram webhook payload.
func (t *TelegramAdapter) ProcessWebhook(data []byte) (*InboundMessage, error) {
	msgs, err := t.ProcessWebhookBatch(data)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 {
		return nil, nil
	}
	return &msgs[0], nil
}

// ProcessWebhookBatch normalizes a Telegram webhook payload into zero or one
// canonical inbound messages without invoking pipeline behavior.
func (t *TelegramAdapter) ProcessWebhookBatch(data []byte) ([]InboundMessage, error) {
	var update struct {
		UpdateID int64                   `json:"update_id"`
		Message  *telegramMessagePayload `json:"message"`
	}
	if err := json.Unmarshal(data, &update); err != nil {
		return nil, fmt.Errorf("telegram webhook decode: %w", err)
	}
	msg := update.Message
	if msg == nil || msg.Chat == nil {
		return nil, nil
	}
	media := telegramMediaAttachments(msg)
	if len(media) > 0 {
		var err error
		media, err = t.hydrateTelegramMedia(context.Background(), media)
		if err != nil {
			return nil, err
		}
	}
	content := telegramMessageContent(msg)
	if content == "" && len(media) == 0 {
		return nil, nil
	}

	chatID := msg.Chat.ID
	if !t.admissionGateAllows(chatID, content) {
		notifyDeniedSender("telegram", strconv.FormatInt(chatID, 10))
		return nil, nil
	}

	senderID := ""
	if msg.From != nil {
		senderID = strconv.FormatInt(msg.From.ID, 10)
	}

	inbound := InboundMessage{
		ID:        strconv.FormatInt(msg.MessageID, 10),
		Platform:  "telegram",
		SenderID:  senderID,
		ChatID:    strconv.FormatInt(chatID, 10),
		Content:   content,
		Timestamp: time.Unix(msg.Date, 0),
		Media:     media,
		Metadata:  telegramInboundMetadata(msg, telegramBotIDFromToken(t.cfg.Token), t.botUsernameLower(context.Background())),
	}
	SanitizeInbound(&inbound)
	return []InboundMessage{inbound}, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// telegramBotIDFromToken extracts the bot's own numeric user id from its API
// token, which is formatted "<botid>:<authsecret>". Returns 0 if the token is
// empty or malformed. This avoids a getMe round-trip just to recognize replies
// addressed to the bot.
func telegramBotIDFromToken(token string) int64 {
	idPart, _, found := strings.Cut(token, ":")
	if !found {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimSpace(idPart), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// telegramInboundMetadata builds the canonical inbound metadata shared by the
// long-poll and webhook paths: the group flag and chat type drive the group
// addressability gate, and reply_to_bot marks a message that replies to one of the
// bot's own messages (a first-class "addressed" signal for ReplyFilter, alongside
// an @mention). sender_username is retained for identity display.
func telegramInboundMetadata(msg *telegramMessagePayload, botID int64, botUsername string) map[string]any {
	metadata := map[string]any{
		"is_group": telegramChatIsGroup(msg.Chat.Type, msg.Chat.ID),
	}
	if msg.Chat.Type != "" {
		metadata["chat_type"] = msg.Chat.Type
	}
	if msg.From != nil && msg.From.Username != "" {
		metadata["sender_username"] = msg.From.Username
	}
	if botID != 0 && msg.ReplyTo != nil && msg.ReplyTo.From != nil && msg.ReplyTo.From.ID == botID {
		metadata["reply_to_bot"] = true
	}
	// Explicit @-mention of THIS bot's handle (not a display-name substring), so the
	// group addressability gate matches the operator's "recognize when called by name"
	// intent and disambiguates in a multi-bot group.
	if containsBotMention(telegramMessageContent(msg), botUsername) {
		metadata["mentions_bot"] = true
	}
	return metadata
}

func telegramChatIsGroup(chatType string, chatID int64) bool {
	switch chatType {
	case "group", "supergroup":
		return true
	case "private":
		return false
	}
	return chatID < 0
}

// chunkText splits text into chunks of at most maxLen bytes.
func chunkText(text string, maxLen int) []string {
	if len(text) <= maxLen {
		return []string{text}
	}
	var chunks []string
	for len(text) > 0 {
		end := maxLen
		if end > len(text) {
			end = len(text)
		}
		chunks = append(chunks, text[:end])
		text = text[end:]
	}
	return chunks
}
