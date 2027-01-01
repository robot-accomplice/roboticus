// Code organization: part of package channel, split from telegram.go (~500-line cap).
package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"roboticus/internal/textutil"
)

const maxTelegramReplyContextBytes = 2000

func telegramMessageContent(msg *telegramMessagePayload) string {
	if msg == nil {
		return ""
	}
	if strings.TrimSpace(msg.Text) != "" {
		return strings.TrimSpace(msg.Text)
	}
	return strings.TrimSpace(msg.Caption)
}

// telegramContentWithReplyContext prepends the replied-to message's text or caption
// when a Telegram user replies to an earlier message (including the bot's own messages,
// such as proactive outreach or scheduled reminders). Raw admission and @-mention checks
// still use telegramMessageContent(msg) so quoted text cannot spoof commands or mentions.
func telegramContentWithReplyContext(msg *telegramMessagePayload, botID int64) string {
	content := telegramMessageContent(msg)
	if msg == nil || msg.ReplyTo == nil {
		return content
	}
	quoted := telegramMessageContent(msg.ReplyTo)
	if quoted == "" {
		return content
	}
	if len(quoted) > maxTelegramReplyContextBytes {
		quoted = strings.TrimSpace(textutil.TruncateBytes(quoted, maxTelegramReplyContextBytes)) + "..."
	}
	label := "earlier message"
	switch {
	case botID != 0 && msg.ReplyTo.From != nil && msg.ReplyTo.From.ID == botID:
		label = "your previous message"
	case msg.ReplyTo.From != nil && strings.TrimSpace(msg.ReplyTo.From.Username) != "":
		label = "@" + strings.TrimSpace(msg.ReplyTo.From.Username)
	}
	header := fmt.Sprintf("[Replying to %s:\n%s\n]", label, quoted)
	if content == "" {
		return header
	}
	return header + "\n\n" + content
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
