package channel

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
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
	client        core.HTTPDoer
	lastUpdateID  int64
	mu            sync.Mutex
	messageBuffer []InboundMessage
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
	Date     int64           `json:"date"`
	Text     string          `json:"text"`
	Caption  string          `json:"caption"`
	Voice    *telegramFile   `json:"voice"`
	Audio    *telegramFile   `json:"audio"`
	Video    *telegramFile   `json:"video"`
	Document *telegramFile   `json:"document"`
	Photo    []telegramPhoto `json:"photo"`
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
func NewTelegramAdapterWithHTTP(cfg TelegramConfig, httpClient core.HTTPDoer) *TelegramAdapter {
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

		msg := update.Message
		if msg == nil || msg.Chat == nil {
			continue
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
			continue
		}

		chatID := strconv.FormatInt(msg.Chat.ID, 10)
		if !t.isChatAllowed(msg.Chat.ID) {
			log.Debug().Str("chat_id", chatID).Msg("telegram: chat not in allowlist")
			continue
		}

		senderID := ""
		if msg.From != nil {
			senderID = strconv.FormatInt(msg.From.ID, 10)
		}

		metadata := map[string]any{
			"is_group": telegramChatIsGroup(msg.Chat.Type, msg.Chat.ID),
		}
		if msg.Chat.Type != "" {
			metadata["chat_type"] = msg.Chat.Type
		}
		if msg.From != nil && msg.From.Username != "" {
			metadata["sender_username"] = msg.From.Username
		}

		messages = append(messages, InboundMessage{
			ID:        strconv.FormatInt(msg.MessageID, 10),
			Platform:  "telegram",
			SenderID:  senderID,
			ChatID:    chatID,
			Content:   content,
			Timestamp: time.Unix(msg.Date, 0),
			Media:     media,
			Metadata:  metadata,
		})
	}

	if len(messages) == 0 {
		return nil, nil
	}

	t.mu.Lock()
	t.messageBuffer = appendInboundMessages("telegram", t.messageBuffer, messages[1:]...)
	t.mu.Unlock()
	return &messages[0], nil
}

func (t *TelegramAdapter) isChatAllowed(chatID int64) bool {
	if len(t.cfg.AllowedChatIDs) == 0 {
		return !t.cfg.DenyOnEmpty
	}
	for _, id := range t.cfg.AllowedChatIDs {
		if id == chatID {
			return true
		}
	}
	return false
}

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
		for _, rawChunk := range chunkText(raw, 4096) {
			formattedChunk := FormatFor("telegram").Format(rawChunk)
			if err := t.sendMessage(ctx, msg.RecipientID, formattedChunk, rawChunk); err != nil {
				return err
			}
		}
		return nil
	}

	chunks := chunkText(msg.Content, 4096)
	for _, chunk := range chunks {
		if err := t.sendMessage(ctx, msg.RecipientID, chunk, telegramUnescapeMarkdownV2(chunk)); err != nil {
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
			trimmed = trimmed[:1024]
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

func (t *TelegramAdapter) sendMessage(ctx context.Context, chatID, text, plainFallback string) error {
	// Try MarkdownV2 first.
	err := t.postMessage(ctx, chatID, text, "MarkdownV2")
	if err != nil {
		// Fallback to plain text.
		return t.postMessage(ctx, chatID, plainFallback, "")
	}
	return nil
}

func (t *TelegramAdapter) postMessage(ctx context.Context, chatID, text, parseMode string) error {
	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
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
	if !t.isChatAllowed(chatID) {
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
		Metadata: map[string]any{
			"is_group": telegramChatIsGroup(msg.Chat.Type, chatID),
		},
	}
	if msg.Chat.Type != "" {
		inbound.Metadata["chat_type"] = msg.Chat.Type
	}
	if msg.From != nil && msg.From.Username != "" {
		inbound.Metadata["sender_username"] = msg.From.Username
	}
	SanitizeInbound(&inbound)
	return []InboundMessage{inbound}, nil
}

func telegramMessageContent(msg *telegramMessagePayload) string {
	if msg == nil {
		return ""
	}
	if strings.TrimSpace(msg.Text) != "" {
		return strings.TrimSpace(msg.Text)
	}
	return strings.TrimSpace(msg.Caption)
}

func telegramMediaAttachments(msg *telegramMessagePayload) []MediaAttachment {
	if msg == nil {
		return nil
	}
	var media []MediaAttachment
	if photo, ok := largestTelegramPhoto(msg.Photo); ok {
		media = append(media, MediaAttachment{
			Type:        MediaImage,
			TransportID: photo.FileID,
			Filename:    photo.FileUniqueID + ".jpg",
			ContentType: "image/jpeg",
			SizeBytes:   photo.FileSize,
			Caption:     msg.Caption,
		})
	}
	if msg.Voice != nil {
		media = append(media, telegramFileAttachment(MediaAudio, *msg.Voice, "voice.ogg", msg.Caption))
	}
	if msg.Audio != nil {
		media = append(media, telegramFileAttachment(MediaAudio, *msg.Audio, "audio", msg.Caption))
	}
	if msg.Video != nil {
		media = append(media, telegramFileAttachment(MediaVideo, *msg.Video, "video", msg.Caption))
	}
	if msg.Document != nil {
		media = append(media, telegramFileAttachment(MediaDocument, *msg.Document, "document", msg.Caption))
	}
	return media
}

func (t *TelegramAdapter) hydrateTelegramMedia(ctx context.Context, media []MediaAttachment) ([]MediaAttachment, error) {
	out := make([]MediaAttachment, 0, len(media))
	for _, item := range media {
		if strings.TrimSpace(item.TransportID) == "" || len(item.Data) > 0 {
			out = append(out, item)
			continue
		}
		data, filename, err := t.downloadTelegramFile(ctx, item.TransportID)
		if err != nil {
			return nil, err
		}
		item.Data = data
		if item.Filename == "" {
			item.Filename = filename
		}
		if item.SizeBytes == 0 {
			item.SizeBytes = int64(len(data))
		}
		out = append(out, item)
	}
	return out, nil
}

func (t *TelegramAdapter) downloadTelegramFile(ctx context.Context, fileID string) ([]byte, string, error) {
	body, _ := json.Marshal(map[string]string{"file_id": fileID})
	req, err := http.NewRequestWithContext(ctx, "POST", t.apiURL("getFile"), bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return nil, "", fmt.Errorf("telegram getFile %d: %s", resp.StatusCode, string(errBody))
	}
	var result struct {
		OK     bool `json:"ok"`
		Result struct {
			FilePath string `json:"file_path"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, "", fmt.Errorf("telegram getFile decode: %w", err)
	}
	if !result.OK || strings.TrimSpace(result.Result.FilePath) == "" {
		return nil, "", fmt.Errorf("telegram getFile returned no file path")
	}
	downloadURL := fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", t.cfg.Token, result.Result.FilePath)
	downloadReq, err := http.NewRequestWithContext(ctx, "GET", downloadURL, nil)
	if err != nil {
		return nil, "", err
	}
	downloadResp, err := t.client.Do(downloadReq)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = downloadResp.Body.Close() }()
	if downloadResp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(downloadResp.Body)
		return nil, "", fmt.Errorf("telegram file download %d: %s", downloadResp.StatusCode, string(errBody))
	}
	const maxTelegramFileBytes = 20 << 20 // Telegram Bot API caps downloadable files at 20 MiB
	data, err := io.ReadAll(io.LimitReader(downloadResp.Body, maxTelegramFileBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxTelegramFileBytes {
		return nil, "", fmt.Errorf("telegram file exceeds %d byte limit", maxTelegramFileBytes)
	}
	return data, result.Result.FilePath, nil
}

func telegramFileAttachment(kind MediaType, file telegramFile, fallbackName, caption string) MediaAttachment {
	return MediaAttachment{
		Type:        kind,
		TransportID: file.FileID,
		Filename:    firstNonEmpty(file.FileName, fallbackName),
		ContentType: file.MimeType,
		SizeBytes:   file.FileSize,
		Caption:     caption,
	}
}

func largestTelegramPhoto(photos []telegramPhoto) (telegramPhoto, bool) {
	if len(photos) == 0 {
		return telegramPhoto{}, false
	}
	best := photos[0]
	for _, photo := range photos[1:] {
		if photo.FileSize > best.FileSize || (photo.FileSize == best.FileSize && photo.Width*photo.Height > best.Width*best.Height) {
			best = photo
		}
	}
	return best, true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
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
