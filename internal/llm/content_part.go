package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	ContentPartText        = "text"
	ContentPartImageURL    = "image_url"
	ContentPartImageBase64 = "image_base64"
	ContentPartFileRef     = "file_ref"
	ContentPartAudioRef    = "audio_ref"
	ContentPartCameraFrame = "camera_frame"

	ConsentUnknown = "unknown"
	ConsentGranted = "granted"
	ConsentDenied  = "denied"

	RetentionUnknown   = "unknown"
	RetentionEphemeral = "ephemeral"
	RetentionPersisted = "persisted"
	RetentionRedacted  = "redacted"

	SourceVoice     = "voice"
	SourceCamera    = "camera"
	SourceVideo     = "video"
	SourceWeb       = "web"
	SourceUpload    = "upload"
	SourceClipboard = "clipboard"
	SourceChannel   = "channel"
	SourceFile      = "filesystem"

	ProvenanceUserSupplied  = "user_supplied"
	ProvenanceAgentCaptured = "agent_captured"
	ProvenanceToolResult    = "tool_result"
	// ProvenanceForwarded marks text the sender relayed from someone else, such as a
	// forwarded chat message. The sender transmitted it; the sender did not write it.
	ProvenanceForwarded = "forwarded"

	MediaTypeImageJPEG = "image/jpeg"
	MediaTypeAudioWAV  = "audio/wav"
	MediaTypeVideoMP4  = "video/mp4"

	EphemeralVoiceStoragePrefix  = "ephemeral://voice/"
	EphemeralCameraStoragePrefix = "ephemeral://camera/"
	EphemeralVideoStoragePrefix  = "ephemeral://video/"
	// MessageChannelStoragePrefix names channel media whose bytes are stored with their message.
	MessageChannelStoragePrefix = "message://channel/"
)

// ContentPart represents one canonical element of a multimodal message.
// When a Message has non-nil ContentParts, they take precedence over Content.
//
// Transport adapters may populate these fields, but interpretation, retention,
// model routing, and memory intake are owned by runtime/pipeline services.
type ContentPart struct {
	Type string `json:"type"` // text, image_url, image_base64, file_ref, audio_ref, camera_frame

	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	Source     string `json:"source,omitempty"`      // upload, camera, clipboard, channel, filesystem, etc.
	Provenance string `json:"provenance,omitempty"`  // user_supplied, agent_captured, tool_result, etc.
	StorageRef string `json:"storage_ref,omitempty"` // durable or ephemeral runtime-owned media reference.
	Consent    string `json:"consent,omitempty"`     // unknown, granted, denied.
	Retention  string `json:"retention,omitempty"`   // unknown, ephemeral, persisted, redacted.
	Redacted   bool   `json:"redacted,omitempty"`

	// Backend and Model name the engine that produced a transcribed or synthesized
	// media part (e.g. the STT backend and model for an audio_ref), so a turn record
	// names which engine produced it rather than discarding that provenance. Empty
	// when the producing engine is unknown or not applicable.
	Backend string `json:"backend,omitempty"`
	Model   string `json:"model,omitempty"`

	// Text content (type=text).
	Text string `json:"text,omitempty"`

	// Image URL (type=image_url).
	URL    string `json:"url,omitempty"`
	Detail string `json:"detail,omitempty"` // auto, low, high

	// Inline base64 media (currently image_base64).
	Data string `json:"data,omitempty"` // base64-encoded payload
}

// TextPart creates a text content part.
func TextPart(text string) ContentPart {
	return ContentPart{Type: ContentPartText, Text: text}
}

// ImageURLPart creates an image URL content part.
func ImageURLPart(url string) ContentPart {
	return ContentPart{Type: ContentPartImageURL, URL: url, Detail: "auto"}
}

// ImageBase64Part creates an inline base64 image content part.
func ImageBase64Part(mediaType, data string) ContentPart {
	return ContentPart{Type: ContentPartImageBase64, MediaType: mediaType, Data: data}
}

// PerceivableMediaParts returns the parts that carry viewable image media (an
// inline image or a captured camera frame) a vision-capable provider would
// consume. A text-only provider path drops these when it flattens a message to a
// transcript, so the normalizer uses this to detect that flattening silently
// discards media the model was told it could see, and to say so instead of
// handing back a bare summary the model will hallucinate a picture over.
func PerceivableMediaParts(parts []ContentPart) []ContentPart {
	var media []ContentPart
	for _, p := range parts {
		switch p.Type {
		case ContentPartImageURL, ContentPartImageBase64, ContentPartCameraFrame:
			media = append(media, p)
		}
	}
	return media
}

// IsMultimodal returns true if the parts contain any non-text content.
func IsMultimodal(parts []ContentPart) bool {
	for _, p := range parts {
		if p.Type != ContentPartText {
			return true
		}
	}
	return false
}

// ValidateContentParts enforces the canonical message-part contract before
// connector-provided media enters session history or provider dispatch.
func ValidateContentParts(parts []ContentPart) error {
	for i, part := range parts {
		if err := ValidateContentPart(part); err != nil {
			return fmt.Errorf("content part %d: %w", i, err)
		}
	}
	return nil
}

// ValidateContentPart validates a single canonical message part.
func ValidateContentPart(part ContentPart) error {
	switch strings.TrimSpace(part.Type) {
	case ContentPartText:
		if strings.TrimSpace(part.Text) == "" {
			return fmt.Errorf("text part requires text")
		}
	case ContentPartImageURL:
		if strings.TrimSpace(part.URL) == "" {
			return fmt.Errorf("image_url part requires url")
		}
	case ContentPartImageBase64:
		if strings.TrimSpace(part.MediaType) == "" || strings.TrimSpace(part.Data) == "" {
			return fmt.Errorf("image_base64 part requires media_type and data")
		}
	case ContentPartFileRef, ContentPartAudioRef, ContentPartCameraFrame:
		if strings.TrimSpace(part.StorageRef) == "" && strings.TrimSpace(part.URL) == "" && strings.TrimSpace(part.Data) == "" {
			return fmt.Errorf("%s part requires storage_ref, url, or data", part.Type)
		}
	default:
		return fmt.Errorf("unsupported content part type %q", part.Type)
	}
	if part.Consent != "" && !isKnownPartState(part.Consent, ConsentUnknown, ConsentGranted, ConsentDenied) {
		return fmt.Errorf("unsupported consent state %q", part.Consent)
	}
	if part.Retention != "" && !isKnownPartState(part.Retention, RetentionUnknown, RetentionEphemeral, RetentionPersisted, RetentionRedacted) {
		return fmt.Errorf("unsupported retention decision %q", part.Retention)
	}
	return nil
}

func isKnownPartState(value string, allowed ...string) bool {
	for _, item := range allowed {
		if value == item {
			return true
		}
	}
	return false
}

// ContentPartsTextProjection returns the text projection used by text-only
// storage, context budgeting, and providers that do not support multimodal
// payloads yet. It must never claim to have interpreted media.
func ContentPartsTextProjection(parts []ContentPart) string {
	var b strings.Builder
	for _, part := range parts {
		line := contentPartProjectionLine(part)
		if strings.TrimSpace(line) == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}

func contentPartProjectionLine(part ContentPart) string {
	switch part.Type {
	case ContentPartText:
		return part.Text
	case ContentPartImageURL:
		return "[image url: " + part.URL + "]"
	case ContentPartImageBase64:
		return "[image: " + firstNonEmpty(part.Name, part.MediaType, "inline image") + "]"
	case ContentPartFileRef:
		return "[file: " + firstNonEmpty(part.Name, part.StorageRef, part.URL, "file reference") + "]"
	case ContentPartAudioRef:
		if strings.TrimSpace(part.Text) != "" {
			return part.Text
		}
		return "[audio: " + firstNonEmpty(part.Name, part.StorageRef, part.URL, "audio reference") + "]"
	case ContentPartCameraFrame:
		return "[camera frame: " + firstNonEmpty(part.Name, part.StorageRef, part.URL, "captured frame") + "]"
	default:
		return "[media: " + firstNonEmpty(part.Name, part.Type, "unknown part") + "]"
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// MarshalContentPartsJSON serializes canonical parts for session persistence.
func MarshalContentPartsJSON(parts []ContentPart) (string, error) {
	if len(parts) == 0 {
		return "", nil
	}
	if err := ValidateContentParts(parts); err != nil {
		return "", err
	}
	data, err := json.Marshal(parts)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// UnmarshalContentPartsJSON restores persisted canonical parts.
func UnmarshalContentPartsJSON(raw string) ([]ContentPart, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var parts []ContentPart
	if err := json.Unmarshal([]byte(raw), &parts); err != nil {
		return nil, err
	}
	if err := ValidateContentParts(parts); err != nil {
		return nil, err
	}
	return parts, nil
}
