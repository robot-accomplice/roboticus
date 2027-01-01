package channel

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"roboticus/internal/httpx"
	"roboticus/internal/textutil"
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
	isChatAdmitted func(scopeID string) bool
}

// SetChatAdmissionChecker wires the live in-chat group-admission gate (F18): a chat an
// operator admitted with /admit is allowed even if it is not in channels.telegram.
// allowed_chat_ids. The daemon supplies a checker backed by the RBAC admitted-chats table.
//
// The scope id is a string, matching ChatAdmitter and the RBAC table's own column type; the numeric
// chat id is formatted here rather than giving this one adapter a signature of its own.
func (t *TelegramAdapter) SetChatAdmissionChecker(check func(scopeID string) bool) {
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
	// Forward markers. Telegram sends forward_origin on current Bot API versions and the
	// forward_from family on older ones. Any one of them means the text came from elsewhere.
	ForwardOrigin      json.RawMessage `json:"forward_origin"`
	ForwardFrom        json.RawMessage `json:"forward_from"`
	ForwardFromChat    json.RawMessage `json:"forward_from_chat"`
	ForwardSenderName  string          `json:"forward_sender_name"`
	ForwardDate        int64           `json:"forward_date"`
	IsAutomaticForward bool            `json:"is_automatic_forward"`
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

	botID := telegramBotIDFromToken(t.cfg.Token)
	metadata := telegramInboundMetadata(msg, botID, t.botUsernameLower(ctx))

	return &InboundMessage{
		ID:        strconv.FormatInt(msg.MessageID, 10),
		Platform:  "telegram",
		SenderID:  senderID,
		ChatID:    chatID,
		Content:   telegramContentWithReplyContext(msg, botID),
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
	if admitted(t.isChatAdmitted, strconv.FormatInt(chatID, 10)) {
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
		UpdateID      int64                   `json:"update_id"`
		Message       *telegramMessagePayload `json:"message"`
		CallbackQuery *telegramCallbackQuery  `json:"callback_query"`
	}
	if err := json.Unmarshal(data, &update); err != nil {
		return nil, fmt.Errorf("telegram webhook decode: %w", err)
	}
	if update.CallbackQuery != nil {
		if press := t.pressFromCallback(update.CallbackQuery); press != nil {
			return []InboundMessage{*press}, nil
		}
		return nil, nil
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

	botID := telegramBotIDFromToken(t.cfg.Token)
	inbound := InboundMessage{
		ID:        strconv.FormatInt(msg.MessageID, 10),
		Platform:  "telegram",
		SenderID:  senderID,
		ChatID:    strconv.FormatInt(chatID, 10),
		Content:   telegramContentWithReplyContext(msg, botID),
		Timestamp: time.Unix(msg.Date, 0),
		Media:     media,
		Metadata:  telegramInboundMetadata(msg, botID, t.botUsernameLower(context.Background())),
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
	if telegramMessageIsForwarded(msg) {
		metadata["is_forwarded"] = true
	}
	if msg.Chat.Type != "" {
		metadata["chat_type"] = msg.Chat.Type
	}
	if msg.From != nil && msg.From.Username != "" {
		metadata["sender_username"] = msg.From.Username
	}
	if msg.ReplyTo != nil {
		if msg.ReplyTo.MessageID != 0 {
			metadata["reply_to_message_id"] = strconv.FormatInt(msg.ReplyTo.MessageID, 10)
		}
		if quoted := telegramMessageContent(msg.ReplyTo); quoted != "" {
			metadata["reply_to_text"] = quoted
		}
		if botID != 0 && msg.ReplyTo.From != nil && msg.ReplyTo.From.ID == botID {
			metadata["reply_to_bot"] = true
		}
	}
	// Explicit @-mention of THIS bot's handle (not a display-name substring), so the
	// group addressability gate matches the operator's "recognize when called by name"
	// intent and disambiguates in a multi-bot group.
	if containsBotMention(telegramMessageContent(msg), botUsername) {
		metadata["mentions_bot"] = true
	}
	return metadata
}

// telegramMessageIsForwarded reports whether the message relays someone else's message.
// A forwarded message reaches the session with role "user", but the operator did not write
// its text, so the operator-chat auto-approval must not read it as the operator's words.
func telegramMessageIsForwarded(msg *telegramMessagePayload) bool {
	return len(msg.ForwardOrigin) > 0 || len(msg.ForwardFrom) > 0 || len(msg.ForwardFromChat) > 0 ||
		msg.ForwardSenderName != "" || msg.ForwardDate != 0 || msg.IsAutomaticForward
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
		// Cut on a rune boundary: a split character arrives as two invalid halves, one per message.
		chunk := textutil.TruncateBytes(text, maxLen)
		if chunk == "" {
			// maxLen is smaller than the first rune; send the rune whole rather than loop forever.
			_, size := utf8.DecodeRuneInString(text)
			chunk = text[:size]
		}
		chunks = append(chunks, chunk)
		text = text[len(chunk):]
	}
	return chunks
}
