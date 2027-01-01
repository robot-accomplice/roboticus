package mediaingress

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/voice"
)

// Result is the canonical pipeline-facing representation of a surface message.
type Result struct {
	Content string
	Parts   []llm.ContentPart
}

// Prepare converts transport-normalized media into canonical pipeline content
// without letting connectors perform speech, vision, routing, or retention policy.
func Prepare(ctx context.Context, cfg core.Config, content string, media []channel.MediaAttachment) (*Result, error) {
	result := &Result{Content: strings.TrimSpace(content)}
	for _, item := range media {
		part, text, err := prepareOne(ctx, cfg, item)
		if err != nil {
			return nil, err
		}
		if part.Type != "" {
			result.Parts = append(result.Parts, part)
		}
		if strings.TrimSpace(text) != "" && result.Content == "" {
			result.Content = strings.TrimSpace(text)
		}
	}
	if result.Content != "" && len(result.Parts) > 0 {
		result.Parts = append([]llm.ContentPart{{Type: llm.ContentPartText, Text: result.Content}}, result.Parts...)
	}
	if result.Content == "" && len(result.Parts) > 0 {
		result.Content = llm.ContentPartsTextProjection(result.Parts)
	}
	if len(result.Parts) > 0 {
		if err := llm.ValidateContentParts(result.Parts); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func prepareOne(ctx context.Context, cfg core.Config, item channel.MediaAttachment) (llm.ContentPart, string, error) {
	switch effectiveMediaType(item) {
	case channel.MediaAudio:
		return prepareAudio(ctx, cfg, item)
	case channel.MediaImage:
		return prepareImage(item), "", nil
	case channel.MediaVideo, channel.MediaDocument:
		return prepareFileRef(item), "", nil
	default:
		return llm.ContentPart{}, "", fmt.Errorf("unsupported media attachment type %q", item.Type)
	}
}

func effectiveMediaType(item channel.MediaAttachment) channel.MediaType {
	if item.Type != channel.MediaDocument {
		return item.Type
	}
	return channel.DetectMediaType(item.ContentType)
}

func prepareAudio(ctx context.Context, cfg core.Config, item channel.MediaAttachment) (llm.ContentPart, string, error) {
	audio, err := attachmentBytes(item)
	if err != nil {
		return llm.ContentPart{}, "", err
	}
	svc, err := voice.NewTranscriptionService(voice.ConfigFromCore(cfg))
	if err != nil {
		return llm.ContentPart{}, "", err
	}
	req := voice.TranscriptionRequest{
		Audio:         audio,
		Format:        audioFormat(item),
		SourceChannel: llm.SourceVoice,
		StorageRef:    storageRef(item, "audio"),
		Filename:      item.Filename,
		ContentType:   item.ContentType,
	}
	transcript, err := svc.Transcribe(ctx, req)
	if err != nil {
		return llm.ContentPart{}, "", err
	}
	return voice.AudioContentPart(req, transcript), transcript.Text, nil
}

func prepareImage(item channel.MediaAttachment) llm.ContentPart {
	if len(item.Data) == 0 && item.SourceURL == "" {
		ref := prepareFileRef(item)
		ref.MediaType = firstNonEmpty(ref.MediaType, "image/jpeg")
		return ref
	}
	mediaType := firstNonEmpty(item.ContentType, "image/jpeg")
	part := llm.ImageBase64Part(mediaType, base64.StdEncoding.EncodeToString(item.Data))
	part.Name = item.Filename
	part.SizeBytes = int64(len(item.Data))
	if item.SizeBytes > 0 {
		part.SizeBytes = item.SizeBytes
	}
	part.Source = "channel"
	part.Provenance = llm.ProvenanceUserSupplied
	// The image bytes are stored with the message (session_messages.content_parts_json) and kept:
	// memory curation describes the photo later, so the agent can recall what it holds.
	part.StorageRef = messageStorageRef(item, "image")
	part.Consent = llm.ConsentGranted
	part.Retention = llm.RetentionPersisted
	if len(item.Data) == 0 && item.SourceURL != "" {
		part = llm.ImageURLPart(item.SourceURL)
		part.Name = item.Filename
		part.Source = "channel"
		part.Provenance = llm.ProvenanceUserSupplied
		part.Consent = llm.ConsentGranted
		// Only the link is stored, not the image, so the image itself is not kept.
		part.Retention = llm.RetentionEphemeral
	}
	return part
}

func prepareFileRef(item channel.MediaAttachment) llm.ContentPart {
	return llm.ContentPart{
		Type:       llm.ContentPartFileRef,
		Name:       item.Filename,
		MediaType:  item.ContentType,
		SizeBytes:  item.SizeBytes,
		Source:     "channel",
		Provenance: llm.ProvenanceUserSupplied,
		StorageRef: storageRef(item, string(item.Type)),
		URL:        item.SourceURL,
		Consent:    llm.ConsentGranted,
		Retention:  llm.RetentionEphemeral,
	}
}

func attachmentBytes(item channel.MediaAttachment) ([]byte, error) {
	if len(item.Data) > 0 {
		return item.Data, nil
	}
	rawPath := strings.TrimSpace(item.LocalPath)
	if rawPath == "" {
		return nil, fmt.Errorf("audio attachment has no bytes or local path")
	}
	if strings.Contains(rawPath, "..") {
		return nil, fmt.Errorf("audio attachment local path must not contain traversal")
	}
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return nil, fmt.Errorf("resolve audio attachment path: %w", err)
	}
	for _, base := range []string{os.TempDir(), core.ConfigDir()} {
		if strings.TrimSpace(base) == "" {
			continue
		}
		absBase, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		if strings.HasPrefix(absPath, absBase+string(filepath.Separator)) {
			return os.ReadFile(absPath)
		}
	}
	return nil, fmt.Errorf("audio attachment path %q is outside allowed directories", item.LocalPath)
}

func audioFormat(item channel.MediaAttachment) voice.AudioFormat {
	media := strings.ToLower(item.ContentType)
	name := strings.ToLower(item.Filename)
	localPath := strings.ToLower(item.LocalPath)
	switch {
	case hasOggSignature(item.Data):
		return voice.AudioOgg
	case hasWAVSignature(item.Data):
		return voice.AudioWav
	case hasID3Signature(item.Data):
		return voice.AudioMP3
	case strings.Contains(media, "ogg") || strings.HasSuffix(name, ".ogg"):
		return voice.AudioOgg
	case strings.Contains(media, "opus") || strings.HasSuffix(name, ".opus") || strings.HasSuffix(localPath, ".opus"):
		return voice.AudioOpus
	case strings.Contains(media, "mpeg") || strings.Contains(media, "mp3") || strings.HasSuffix(name, ".mp3") || strings.HasSuffix(localPath, ".mp3"):
		return voice.AudioMP3
	case strings.Contains(media, "aiff") || strings.HasSuffix(name, ".aiff") || strings.HasSuffix(localPath, ".aiff"):
		return voice.AudioAIFF
	case strings.Contains(media, "webm") || strings.HasSuffix(name, ".webm") || strings.HasSuffix(localPath, ".webm"):
		return voice.AudioWebM
	case strings.HasSuffix(name, ".wav") || strings.HasSuffix(localPath, ".wav"):
		return voice.AudioWav
	default:
		return voice.AudioWav
	}
}

func hasOggSignature(data []byte) bool {
	return len(data) >= 4 && string(data[:4]) == "OggS"
}

func hasWAVSignature(data []byte) bool {
	return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE"
}

func hasID3Signature(data []byte) bool {
	return len(data) >= 3 && string(data[:3]) == "ID3"
}

func storageRef(item channel.MediaAttachment, kind string) string {
	return "ephemeral://channel/" + kind + "/" + mediaID(item, kind)
}

// messageStorageRef names media whose bytes are stored with the message that carries it.
func messageStorageRef(item channel.MediaAttachment, kind string) string {
	return llm.MessageChannelStoragePrefix + kind + "/" + mediaID(item, kind)
}

func mediaID(item channel.MediaAttachment, kind string) string {
	id := firstNonEmpty(item.TransportID, item.Filename, filepath.Base(item.LocalPath), kind)
	return strings.ReplaceAll(id, " ", "_")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
